import type { SIPMessage, SIPMessageRole } from "@/queries/sipMessages";

export const roleLabels: Record<SIPMessageRole, string> = {
  pcscf: "P-CSCF",
  icscf: "I-CSCF",
  scscf: "S-CSCF",
  ibcf: "IBCF",
};

export const SIP_METHODS = [
  "ACK",
  "BYE",
  "CANCEL",
  "INFO",
  "INVITE",
  "MESSAGE",
  "NOTIFY",
  "OPTIONS",
  "PRACK",
  "PUBLISH",
  "REFER",
  "REGISTER",
  "SUBSCRIBE",
  "UPDATE",
];

export type StatusColor = "default" | "info" | "success" | "warning" | "error";

export const statusColor = (status?: number): StatusColor => {
  if (status === undefined) return "default";
  if (status < 200) return "info";
  if (status < 300) return "success";
  if (status < 400) return "default";
  if (status < 500) return "warning";
  return "error";
};

export const peerOf = (m: Pick<SIPMessage, "remote" | "trunk_name">) =>
  m.trunk_name ?? m.remote;

export const STATUS_CLASSES = [
  { value: "1xx", label: "1xx Provisional" },
  { value: "2xx", label: "2xx Success" },
  { value: "3xx", label: "3xx Redirection" },
  { value: "4xx", label: "4xx Client Error" },
  { value: "5xx", label: "5xx Server Error" },
  { value: "6xx", label: "6xx Global Failure" },
];

export const formatBytes = (n: number): string => {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return i === 0 ? `${v} B` : `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`;
};

const pad = (n: number, w = 2) => String(n).padStart(w, "0");

export const formatPreciseClock = (iso: string): string => {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${pad(d.getMilliseconds(), 3)}`;
};

export const uriUser = (uri?: string): string | undefined => {
  if (!uri) return undefined;
  const m = /^(?:sips?|tel):([^@;?]+)/i.exec(uri);
  return m ? m[1] : uri;
};

export const plural = (n: number, unit: string) =>
  `${n} ${unit}${n === 1 ? "" : "s"}`;

export const statusTextColor = (status: number): string => {
  const c = statusColor(status);
  return c === "default" ? "text.primary" : `${c}.main`;
};
