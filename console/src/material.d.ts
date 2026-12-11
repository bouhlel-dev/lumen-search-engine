import type { DetailedHTMLProps, HTMLAttributes } from "react";

// Material Web ships framework-agnostic custom elements. These declarations let
// TypeScript accept them in JSX while still allowing element specific props.
type MdElementProps = DetailedHTMLProps<HTMLAttributes<HTMLElement>, HTMLElement> & {
  [key: string]: unknown;
};

type MdFieldProps = MdElementProps & {
  label?: string;
  value?: string | number;
  placeholder?: string;
  type?: string;
  min?: number | string;
  max?: number | string;
  required?: boolean;
  disabled?: boolean;
  error?: boolean;
  "error-text"?: string;
  "supporting-text"?: string;
  name?: string;
};

declare module "react" {
  namespace JSX {
    interface IntrinsicElements {
      "md-filled-button": MdElementProps;
      "md-outlined-button": MdElementProps;
      "md-text-button": MdElementProps;
      "md-filled-tonal-button": MdElementProps;
      "md-icon-button": MdElementProps;
      "md-icon": MdElementProps;
      "md-filter-chip": MdElementProps;
      "md-assist-chip": MdElementProps;
      "md-suggestion-chip": MdElementProps;
      "md-circular-progress": MdElementProps;
      "md-linear-progress": MdElementProps;
      "md-divider": MdElementProps;
      "md-ripple": MdElementProps;
      "md-outlined-text-field": MdFieldProps;
      "md-filled-text-field": MdFieldProps;
      "md-outlined-select": MdFieldProps;
      "md-select-option": MdElementProps;
      "md-switch": MdElementProps;
      "md-checkbox": MdElementProps;
      "md-tabs": MdElementProps;
      "md-primary-tab": MdElementProps;
      "md-outlined-card": MdElementProps;
      "md-elevated-card": MdElementProps;
      "md-filled-card": MdElementProps;
    }
  }
}
