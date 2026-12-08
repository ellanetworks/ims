import {
  apiFetch,
  withQuery,
  type Page,
  type PageParams,
} from "@/queries/utils";

export type SIPMessageRole = "pcscf" | "icscf" | "scscf" | "ibcf";

export const SIP_MESSAGE_ROLES: SIPMessageRole[] = [
  "pcscf",
  "icscf",
  "scscf",
  "ibcf",
];

export type SIPMessageDirection = "received" | "sent";

export interface SIPMessage {
  id: number;
  timestamp: string;
  direction: SIPMessageDirection;
  role: SIPMessageRole;
  interface?: string;
  transport: "udp" | "tcp" | "tls";
  local: string;
  remote: string;
  trunk_id?: string;
  trunk_name?: string;
  method: string;
  status?: number;
  reason?: string;
  call_id: string;
  icid?: string;
  from?: string;
  to?: string;
  request_uri?: string;
  asserted?: string;
  impi?: string;
  size: number;
}

export interface SIPMessageDetail extends SIPMessage {
  raw: string;
}

export interface ListSIPMessagesParams extends PageParams {
  start?: string;
  end?: string;
  callId?: string;
  search?: string;
  method?: string;
  status?: string;
  role?: SIPMessageRole;
  direction?: SIPMessageDirection;
}

export interface SIPMessageSettings {
  enabled: boolean;
  retention_days: number;
  max_size_gb: number;
}

export interface SIPMessageSettingsState extends SIPMessageSettings {
  node: { id: string; name?: string };
  status: { stored_bytes: number; throttled: boolean; dropped_total: number };
}

export const listSIPMessages = (
  params: ListSIPMessagesParams = {},
): Promise<Page<SIPMessage>> =>
  apiFetch<Page<SIPMessage>>(
    withQuery("/api/v1/sip-messages", {
      page: params.page,
      per_page: params.perPage,
      start: params.start,
      end: params.end,
      call_id: params.callId,
      search: params.search,
      method: params.method,
      status: params.status,
      role: params.role,
      direction: params.direction,
    }),
  );

export const getSIPMessage = (id: number): Promise<SIPMessageDetail> =>
  apiFetch<SIPMessageDetail>(`/api/v1/sip-messages/${id}`);

export const clearSIPMessages = (): Promise<{ deleted: number }> =>
  apiFetch<{ deleted: number }>("/api/v1/sip-messages", { method: "DELETE" });

export const getSIPMessageSettings = (): Promise<SIPMessageSettingsState> =>
  apiFetch<SIPMessageSettingsState>("/api/v1/sip-messages/settings");

export const updateSIPMessageSettings = (
  settings: SIPMessageSettings,
): Promise<SIPMessageSettingsState> =>
  apiFetch<SIPMessageSettingsState>("/api/v1/sip-messages/settings", {
    method: "PUT",
    body: settings,
  });
