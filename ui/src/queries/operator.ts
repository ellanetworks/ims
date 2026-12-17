import { apiFetch } from "@/queries/utils";

export interface Numbering {
  country_code: string;
  national_prefix: string;
  international_prefix: string;
  min_national_digits: number;
}

export interface Echo {
  enabled: boolean;
  number: string;
}

export interface Operator {
  mcc: string;
  mnc: string;
  domain: string;
  numbering: Numbering;
  echo: Echo;
}

export const getOperator = (): Promise<Operator> =>
  apiFetch<Operator>("/api/v1/operator");

export const updateOperator = (operator: Operator): Promise<Operator> =>
  apiFetch<Operator>("/api/v1/operator", {
    method: "PUT",
    body: operator,
  });
