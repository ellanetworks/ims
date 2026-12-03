import { useState } from "react";
import { MenuItem, Stack, TextField } from "@mui/material";
import type { Cell, RAT } from "@/queries/emergency";

export interface CellInput {
  rat: RAT;
  mcc: string;
  mnc: string;
  cellIdentity: string;
}

const MCC = /^\d{3}$/;
const MNC = /^\d{2,3}$/;
const ECI = /^[0-9A-Fa-f]{7}$/;
const NCI = /^[0-9A-Fa-f]{9}$/;

export const cellInput = (c: Cell | null): CellInput => ({
  rat: c?.rat ?? "eutra",
  mcc: c?.mcc ?? "",
  mnc: c?.mnc ?? "",
  cellIdentity: c?.cell_identity ?? "",
});

export const cellOf = (c: CellInput): Cell => ({
  rat: c.rat,
  mcc: c.mcc,
  mnc: c.mnc,
  cell_identity: c.cellIdentity.toUpperCase(),
});

const cellErrors = (c: CellInput) => ({
  mcc: MCC.test(c.mcc) ? undefined : "3 digits",
  mnc: MNC.test(c.mnc) ? undefined : "2 or 3 digits",
  cellIdentity: (c.rat === "eutra" ? ECI : NCI).test(c.cellIdentity)
    ? undefined
    : c.rat === "eutra"
      ? "7 hexadecimal digits"
      : "9 hexadecimal digits",
});

export const cellValid = (c: CellInput) =>
  Object.values(cellErrors(c)).every((e) => e === undefined);

export default function CellFields({
  cell,
  onChange,
}: {
  cell: CellInput;
  onChange: (c: CellInput) => void;
}) {
  const [touched, setTouched] = useState<Record<string, boolean>>({});
  const errors = cellErrors(cell);
  const set = (change: Partial<CellInput>) => onChange({ ...cell, ...change });
  const field = (name: keyof typeof errors) => ({
    onBlur: () => setTouched((t) => ({ ...t, [name]: true })),
    error: touched[name] === true && errors[name] !== undefined,
    helperText: touched[name] ? errors[name] : undefined,
  });

  return (
    <>
      <Stack direction="row" spacing={2}>
        <TextField
          select
          label="Radio"
          value={cell.rat}
          onChange={(e) => set({ rat: e.target.value as RAT })}
          sx={{ minWidth: 120 }}
        >
          <MenuItem value="eutra">LTE</MenuItem>
          <MenuItem value="nr">5G NR</MenuItem>
        </TextField>
        <TextField
          label="MCC"
          value={cell.mcc}
          onChange={(e) => set({ mcc: e.target.value.trim() })}
          {...field("mcc")}
        />
        <TextField
          label="MNC"
          value={cell.mnc}
          onChange={(e) => set({ mnc: e.target.value.trim() })}
          {...field("mnc")}
        />
      </Stack>
      <TextField
        label="Cell Identity"
        value={cell.cellIdentity}
        onChange={(e) => set({ cellIdentity: e.target.value.trim() })}
        placeholder={cell.rat === "eutra" ? "019C501" : "00000001A"}
        {...field("cellIdentity")}
        helperText={
          (touched.cellIdentity && errors.cellIdentity) ||
          (cell.rat === "eutra"
            ? "The 28-bit ECI, in hexadecimal."
            : "The 36-bit NCI, in hexadecimal.")
        }
      />
    </>
  );
}
