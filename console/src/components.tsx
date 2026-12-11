import { useEffect, useRef } from "react";

// Thin React adapters around Material Web form controls. The custom elements
// emit native DOM events (not React synthetic events) and own their internal
// input state, so each adapter syncs the value property and listens directly.

export interface Option {
  value: string;
  label: string;
}

interface SelectProps {
  label: string;
  value: string;
  options: Option[];
  onChange: (value: string) => void;
  className?: string;
  disabled?: boolean;
}

export function Select({ label, value, options, onChange, className, disabled }: SelectProps) {
  const ref = useRef<HTMLElement & { value: string }>(null);

  useEffect(() => {
    const el = ref.current;
    if (el && el.value !== value) el.value = value;
  }, [value, options]);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const handler = () => onChange(String(el.value ?? ""));
    el.addEventListener("change", handler);
    return () => el.removeEventListener("change", handler);
  }, [onChange]);

  return (
    <md-outlined-select
      ref={ref as never}
      className={className}
      label={label}
      value={value}
      disabled={disabled}
    >
      {options.map((option) => (
        <md-select-option key={option.value} value={option.value}>
          <div slot="headline">{option.label}</div>
        </md-select-option>
      ))}
    </md-outlined-select>
  );
}

interface TextFieldProps {
  label: string;
  value: string;
  onValue: (value: string) => void;
  placeholder?: string;
  type?: string;
  min?: number | string;
  max?: number | string;
  className?: string;
  leadingIcon?: string;
  supportingText?: string;
  disabled?: boolean;
}

export function TextField({
  label,
  value,
  onValue,
  placeholder,
  type,
  min,
  max,
  className,
  leadingIcon,
  supportingText,
  disabled,
}: TextFieldProps) {
  const ref = useRef<HTMLElement & { value: string }>(null);

  useEffect(() => {
    const el = ref.current;
    if (el && el.value !== value) el.value = value;
  }, [value]);

  return (
    <md-outlined-text-field
      ref={ref as never}
      className={className}
      label={label}
      value={value}
      placeholder={placeholder}
      type={type}
      min={min}
      max={max}
      disabled={disabled}
      supporting-text={supportingText}
      onInput={(event) => onValue((event.currentTarget as unknown as { value: string }).value)}
    >
      {leadingIcon && <md-icon slot="leading-icon">{leadingIcon}</md-icon>}
    </md-outlined-text-field>
  );
}

interface ToggleProps {
  label: string;
  selected: boolean;
  onChange: (selected: boolean) => void;
  disabled?: boolean;
}

export function Toggle({ label, selected, onChange, disabled }: ToggleProps) {
  const ref = useRef<HTMLElement & { selected: boolean }>(null);

  useEffect(() => {
    const el = ref.current;
    if (el && el.selected !== selected) el.selected = selected;
  }, [selected]);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const handler = () => onChange(Boolean(el.selected));
    el.addEventListener("change", handler);
    return () => el.removeEventListener("change", handler);
  }, [onChange]);

  return (
    <label className={`toggle${disabled ? " disabled" : ""}`}>
      <md-switch ref={ref as never} selected={selected} disabled={disabled} />
      <span className="toggle-label">{label}</span>
    </label>
  );
}
