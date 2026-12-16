import type { PortRange } from "../api/types";

export function formatPorts(p: PortRange): string {
  return `${p.protocol}/${p.from === p.to ? p.from : `${p.from}-${p.to}`}`;
}

// The server's rule for the `ports` parameter: no sign, no leading zero, a range strictly ascending.
const PORTS = /^(?:tcp|udp)\/(0|[1-9]\d*)(?:-(0|[1-9]\d*))?$/;
const MAX_PORT = 65535;

export function isPortsParam(s: string): boolean {
  const match = PORTS.exec(s);
  if (!match) return false;
  const from = Number(match[1]);
  const to = match[2] === undefined ? undefined : Number(match[2]);
  return from <= MAX_PORT && (to === undefined || (to <= MAX_PORT && from < to));
}

/** What typed text asks for: no `ports` when empty (any port), tcp when no protocol is named. */
export function readPortsInput(s: string): { ok: true; ports?: string } | { ok: false } {
  const text = s.trim();
  if (text === "") return { ok: true };
  const ports = text.includes("/") ? text : `tcp/${text}`;
  return isPortsParam(ports) ? { ok: true, ports } : { ok: false };
}
