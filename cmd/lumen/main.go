package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lumen-search/lumen/internal/api"
	"github.com/lumen-search/lumen/internal/cluster"
	"github.com/lumen-search/lumen/internal/obs"
	"github.com/lumen-search/lumen/internal/snapshot"
	"google.golang.org/grpc"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if shutdown, err := obs.SetupTracing(ctx, "lumen-"+os.Args[1], ""); err != nil {
		log.Printf("tracing disabled: %v", err)
	} else {
		defer func() { _ = shutdown(context.Background()) }()
	}
	var err error
	switch os.Args[1] {
	case "node":
		err = runNode(ctx, os.Args[2:])
	case "coordinator":
		err = runCoordinator(ctx, os.Args[2:])
	case "gateway":
		err = runGateway(ctx, os.Args[2:])
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown role %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `Lumen - distributed multilingual search

Usage:
  lumen node        --data-dir DIR [--http :8080] [--grpc :8081] [--id node-0] [--meta raft] [--console-dir DIR]
  lumen coordinator --data-dir DIR [--http :8080] [--grpc :8081] [--nodes 3] [--meta raft] [--console-dir DIR]
  lumen gateway     --coordinator HOST:PORT [--http :8080] [--console-dir DIR]

Every role exposes Prometheus metrics at /metrics. Set LUMEN_OTLP_ENDPOINT to an
OTLP/HTTP collector URL to enable trace export.

The coordinator defaults to an in-memory metadata store; pass --meta raft to use
the embedded Raft-backed store, which persists metadata under <data-dir>/meta.

The node and coordinator roles expose both the AIP-style REST API and the gRPC
JSON API. The gateway role exposes REST only and forwards to a coordinator.
`)
}

func openMeta(kind, dataDir, raftID string) (cluster.MetadataStore, func(), error) {
	switch kind {
	case "", "memory":
		return cluster.NewMemoryMetaStore(), func() {}, nil
	case "raft":
		store, err := cluster.NewRaftMetaStore(cluster.RaftOptions{
			NodeID: raftID, DataDir: filepath.Join(dataDir, "meta"), Bootstrap: true,
		})
		if err != nil {
			return nil, nil, err
		}
		return store, func() { _ = store.Close() }, nil
	default:
		return nil, nil, fmt.Errorf("unknown --meta %q (want memory or raft)", kind)
	}
}

func runNode(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "data directory")
	httpAddr := fs.String("http", "127.0.0.1:8080", "REST listen address")
	grpcAddr := fs.String("grpc", "127.0.0.1:8081", "gRPC listen address")
	id := fs.String("id", "node-0", "node id")
	metaKind := fs.String("meta", "memory", "metadata store: memory or raft")
	consoleDir := fs.String("console-dir", "", "optional directory with the built web console")
	_ = fs.Parse(args)

	meta, closeMeta, err := openMeta(*metaKind, *dataDir, *id)
	if err != nil { return err }
	defer closeMeta()
	coord := cluster.NewCoordinator(meta)
	defer coord.Close()
	if err := coord.RegisterNode(ctx, cluster.NodeInfo{ID: *id, Address: *grpcAddr, DataDir: *dataDir, Role: "node"}); err != nil { return err }
	if err := coord.RecoverShards(ctx); err != nil { return err }
	return serve(ctx, api.NewServer(coord), *httpAddr, *grpcAddr, *consoleDir)
}

func runCoordinator(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("coordinator", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "data directory")
	httpAddr := fs.String("http", "127.0.0.1:8080", "REST listen address")
	grpcAddr := fs.String("grpc", "127.0.0.1:8081", "gRPC listen address")
	nodes := fs.Int("nodes", 3, "number of local virtual nodes")
	metaKind := fs.String("meta", "memory", "metadata store: memory or raft")
	raftID := fs.String("raft-id", "lumen-0", "raft server id when --meta raft")
	consoleDir := fs.String("console-dir", "", "optional directory with the built web console")
	_ = fs.Parse(args)
	if *nodes <= 0 { return fmt.Errorf("--nodes must be > 0") }

	meta, closeMeta, err := openMeta(*metaKind, *dataDir, *raftID)
	if err != nil { return err }
	defer closeMeta()
	coord := cluster.NewCoordinator(meta)
	defer coord.Close()
	if store := openSnapshots(); store != nil {
		coord.SetSnapshotStore(store)
		log.Printf("snapshots: bucket %s at %s", os.Getenv("LUMEN_S3_BUCKET"), os.Getenv("LUMEN_S3_ENDPOINT"))
	}
	for i := 0; i < *nodes; i++ {
		id := fmt.Sprintf("node-%d", i)
		info := cluster.NodeInfo{
			ID: id, Address: fmt.Sprintf("127.0.0.1:%d", 9000+i),
			DataDir: filepath.Join(*dataDir, "nodes", id), Role: "node",
		}
		if err := os.MkdirAll(info.DataDir, 0o755); err != nil { return err }
		if err := coord.RegisterNode(ctx, info); err != nil { return err }
	}
	if err := coord.RecoverShards(ctx); err != nil { return err }
	return serve(ctx, api.NewServer(coord), *httpAddr, *grpcAddr, *consoleDir)
}

func runGateway(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	httpAddr := fs.String("http", "127.0.0.1:8080", "REST listen address")
	coordAddr := fs.String("coordinator", "127.0.0.1:8081", "coordinator gRPC address")
	consoleDir := fs.String("console-dir", "", "optional directory with the built web console")
	_ = fs.Parse(args)
	client, err := api.DialClient(ctx, *coordAddr)
	if err != nil { return err }
	defer client.Close()
	metrics := obs.NewMetrics()
	gw := api.NewGateway(client)
	gw.ConsoleDir = *consoleDir
	gw.Metrics = metrics.Handler()
	handler := obs.Tracing(metrics.Instrument(gw))
	srv := &http.Server{Addr: *httpAddr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("gateway REST listening on %s -> %s", *httpAddr, *coordAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) { errCh <- err }
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		return err
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func serve(ctx context.Context, s *api.Server, httpAddr, grpcAddr, consoleDir string) error {
	lis, err := net.Listen("tcp", grpcAddr)
	if err != nil { return err }
	gs := s.GRPCServer()
	go func() {
		log.Printf("gRPC (JSON codec) listening on %s", grpcAddr)
		if err := gs.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) { log.Printf("grpc: %v", err) }
	}()
	metrics := obs.NewMetrics()
	gw := api.NewGateway(s)
	gw.ConsoleDir = consoleDir
	gw.Metrics = metrics.Handler()
	srv := &http.Server{Addr: httpAddr, Handler: obs.Tracing(metrics.Instrument(gw)), ReadHeaderTimeout: 5 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("REST listening on %s", httpAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) { errCh <- err }
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		gs.Stop()
		return err
	}
	gs.GracefulStop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

var grpcStoppedErr = errors.New("grpc: the server has been stopped")

// openSnapshots builds an S3 snapshot store from LUMEN_S3_* environment
// variables. It returns nil (snapshots disabled) when no endpoint is set.
func openSnapshots() *snapshot.Store {
	endpoint := os.Getenv("LUMEN_S3_ENDPOINT")
	bucket := os.Getenv("LUMEN_S3_BUCKET")
	if endpoint == "" || bucket == "" {
		return nil
	}
	store, err := snapshot.New(snapshot.Options{
		Endpoint:  endpoint,
		Bucket:    bucket,
		AccessKey: os.Getenv("LUMEN_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("LUMEN_S3_SECRET_KEY"),
		Region:    os.Getenv("LUMEN_S3_REGION"),
		UseSSL:    strings.EqualFold(os.Getenv("LUMEN_S3_SSL"), "true"),
	})
	if err != nil {
		log.Printf("snapshots disabled: %v", err)
		return nil
	}
	return store
}

