# syntax=docker/dockerfile:1

# --- Web console -----------------------------------------------------------
FROM node:22-alpine AS console
WORKDIR /app
COPY console/package.json console/package-lock.json* ./
RUN npm ci --no-audit --no-fund
COPY console/ ./
RUN npm run build

# --- Go binaries -----------------------------------------------------------
FROM golang:1.27-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/lumen ./cmd/lumen

# --- Runtime ---------------------------------------------------------------
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 lumen \
    && mkdir -p /data /console \
    && chown -R lumen:lumen /data
COPY --from=build /out/lumen /usr/local/bin/lumen
COPY --from=console /app/dist /console
USER lumen
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/lumen"]
CMD ["help"]
