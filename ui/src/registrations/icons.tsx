import type { ReactNode } from "react";

function Icon(props: { className: string; children: ReactNode }) {
  return (
    <svg
      className={props.className}
      aria-hidden="true"
      width="16"
      height="16"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinejoin="round"
      strokeLinecap="round"
    >
      {props.children}
    </svg>
  );
}

export function InfoIcon() {
  return (
    <Icon className="reg-icon">
      <circle cx="8" cy="8" r="5.5" />
      <path d="M8 7.5v3.2M8 5.2v.1" />
    </Icon>
  );
}

export function SuccessIcon() {
  return (
    <Icon className="reg-icon reg-icon-success">
      <circle cx="8" cy="8" r="5.5" />
      <path d="m5.6 8.2 1.7 1.7 3.1-3.6" />
    </Icon>
  );
}

export function CurrentIcon() {
  return (
    <Icon className="reg-icon reg-icon-current">
      <circle cx="8" cy="8" r="5.5" />
      <circle cx="8" cy="8" r="2" fill="currentColor" />
    </Icon>
  );
}

export function NextIcon() {
  return (
    <Icon className="reg-icon reg-icon-next">
      <circle cx="8" cy="8" r="5.5" />
    </Icon>
  );
}

export function AlertIcon() {
  return (
    <Icon className="reg-icon">
      <circle cx="8" cy="8" r="5.5" />
      <path d="M8 5v3.4M8 10.6v.1" />
    </Icon>
  );
}
