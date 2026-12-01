import { apiFetch, type Page, withQuery } from "@/queries/utils";

export type EmergencyAction = "accept" | "alternative_service";

export interface EmergencyNumber {
  number: string;
  service_urn: string;
  action: EmergencyAction;
}

export type ProviderIDSeries = "" | "NENA" | "EENA" | "domain";

export interface ProviderInfo {
  name: string;
  id: string;
  id_series: ProviderIDSeries;
  contact: string;
  languages: string[];
}

export interface Emergency {
  enabled: boolean;
  reason: string;
  service_urns: string[];
  numbers: EmergencyNumber[];
  provider?: ProviderInfo;
}

export type RAT = "eutra" | "nr";

export interface Cell {
  rat: RAT;
  mcc: string;
  mnc: string;
  cell_identity: string;
}

export type EmergencyRequestURI = "urn" | "number";

export interface EmergencyRouteParams {
  name: string;
  cell: Cell | null;
  trunks: string[];
  request_uri: EmergencyRequestURI;
  number: string;
}

export interface EmergencyRoute extends EmergencyRouteParams {
  id: string;
}

export interface CivicAddress {
  country: string;
  A1?: string;
  A3?: string;
  RD?: string;
  HNO?: string;
  PC?: string;
  BLD?: string;
  FLR?: string;
  UNIT?: string;
  ROOM?: string;
}

export interface CellLocationParams {
  cell: Cell;
  latitude: number;
  longitude: number;
  radius_m: number;
  civic_address: CivicAddress | null;
  civic_validated_at: string | null;
}

export interface CellLocation extends CellLocationParams {
  id: string;
  updated_at: string;
}

export const SOS_URN = "urn:service:sos";

export const getEmergency = (): Promise<Emergency> =>
  apiFetch<Emergency>("/api/v1/emergency");

export const updateEmergency = (e: Emergency): Promise<Emergency> =>
  apiFetch<Emergency>("/api/v1/emergency", { method: "PUT", body: e });

export const listEmergencyRoutes = async (): Promise<EmergencyRoute[]> => {
  const { items } = await apiFetch<{ items: EmergencyRoute[] }>(
    "/api/v1/emergency-routes",
  );
  return items;
};

export const createEmergencyRoute = (
  r: EmergencyRouteParams,
): Promise<EmergencyRoute> =>
  apiFetch<EmergencyRoute>("/api/v1/emergency-routes", {
    method: "POST",
    body: r,
  });

export const updateEmergencyRoute = (
  id: string,
  r: EmergencyRouteParams,
): Promise<EmergencyRoute> =>
  apiFetch<EmergencyRoute>(`/api/v1/emergency-routes/${id}`, {
    method: "PUT",
    body: r,
  });

export const deleteEmergencyRoute = (id: string): Promise<void> =>
  apiFetch<void>(`/api/v1/emergency-routes/${id}`, { method: "DELETE" });

export const listCellLocations = (
  page: number,
  perPage: number,
): Promise<Page<CellLocation>> =>
  apiFetch<Page<CellLocation>>(
    withQuery("/api/v1/cell-locations", { page, per_page: perPage }),
  );

export const createCellLocation = (
  l: CellLocationParams,
): Promise<CellLocation> =>
  apiFetch<CellLocation>("/api/v1/cell-locations", { method: "POST", body: l });

export const updateCellLocation = (
  id: string,
  l: CellLocationParams,
): Promise<CellLocation> =>
  apiFetch<CellLocation>(`/api/v1/cell-locations/${id}`, {
    method: "PUT",
    body: l,
  });

export const deleteCellLocation = (id: string): Promise<void> =>
  apiFetch<void>(`/api/v1/cell-locations/${id}`, { method: "DELETE" });

export const cellName = (c: Cell): string =>
  `${c.mcc}-${c.mnc}-${c.cell_identity}`;

export const coverage = (r: { cell: Cell | null }): string =>
  r.cell ? `Cell ${cellName(r.cell)}` : "Default";

export const actionLabels: Record<EmergencyAction, string> = {
  accept: "Accept",
  alternative_service: "Alternative service",
};
