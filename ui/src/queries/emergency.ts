import { apiFetch } from "@/queries/utils";

export type EmergencyAction = "accept" | "alternative_service";

export interface EmergencyNumber {
  number: string;
  service_urn: string;
  action: EmergencyAction;
}

export interface Emergency {
  enabled: boolean;
  reason: string;
  registration_expires: number;
  service_urns: string[];
  numbers: EmergencyNumber[];
}

export const SOS_URN = "urn:service:sos";

export const getEmergency = (): Promise<Emergency> =>
  apiFetch<Emergency>("/api/v1/emergency");

export const updateEmergency = (e: Emergency): Promise<Emergency> =>
  apiFetch<Emergency>("/api/v1/emergency", { method: "PUT", body: e });

export const actionLabels: Record<EmergencyAction, string> = {
  accept: "Accept",
  alternative_service: "Alternative service",
};
