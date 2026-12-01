import { useState } from "react";
import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
  Stack,
  TextField,
  Typography,
} from "@mui/material";
import { ExpandMore as ExpandMoreIcon } from "@mui/icons-material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import CellFields, {
  cellInput,
  cellOf,
  cellValid,
} from "@/components/CellFields";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  type CellLocation,
  type CellLocationParams,
  type CivicAddress,
  createCellLocation,
  updateCellLocation,
} from "@/queries/emergency";

const CIVIC_FIELDS: [keyof CivicAddress, string][] = [
  ["country", "Country"],
  ["A1", "State or Province"],
  ["A3", "City"],
  ["RD", "Road"],
  ["HNO", "House Number"],
  ["PC", "Postal Code"],
  ["BLD", "Building"],
  ["FLR", "Floor"],
  ["UNIT", "Unit"],
  ["ROOM", "Room"],
];

const COUNTRY = /^[A-Z]{2}$/;

const inRange = (s: string, lo: number, hi: number) => {
  const n = Number(s);
  return s.trim() !== "" && Number.isFinite(n) && n >= lo && n <= hi;
};

export default function CellLocationDialog({
  location,
  onClose,
}: {
  location?: CellLocation;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [cell, setCell] = useState(() => cellInput(location?.cell ?? null));
  const [latitude, setLatitude] = useState(String(location?.latitude ?? ""));
  const [longitude, setLongitude] = useState(String(location?.longitude ?? ""));
  const [radius, setRadius] = useState(String(location?.radius_m ?? ""));
  const [civic, setCivic] = useState<CivicAddress>(
    location?.civic_address ?? { country: "" },
  );
  const [validatedAt, setValidatedAt] = useState(
    location?.civic_validated_at?.slice(0, 10) ?? "",
  );
  const [touched, setTouched] = useState<Record<string, boolean>>({});

  const mutation = useMutation({
    mutationFn: (params: CellLocationParams) =>
      location
        ? updateCellLocation(location.id, params)
        : createCellLocation(params),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["cell-locations"] });
      showSnackbar(
        location
          ? "Location updated successfully."
          : "Location created successfully.",
        "success",
      );
      onClose();
    },
  });

  const civicSet = Object.values(civic).some((v) => (v ?? "").trim() !== "");
  const errors: Record<string, string | undefined> = {
    latitude: inRange(latitude, -90, 90) ? undefined : "-90 to 90",
    longitude: inRange(longitude, -180, 180) ? undefined : "-180 to 180",
    radius:
      inRange(radius, 0, 100000) && Number(radius) > 0
        ? undefined
        : "More than 0, at most 100000",
    country:
      !civicSet || COUNTRY.test(civic.country)
        ? undefined
        : "Two capital letters, as in US",
    validatedAt:
      validatedAt !== "" && !civicSet ? "Needs a civic address" : undefined,
  };
  const valid =
    cellValid(cell) && Object.values(errors).every((e) => e === undefined);

  const field = (name: string) => ({
    onBlur: () => setTouched((t) => ({ ...t, [name]: true })),
    error: touched[name] === true && errors[name] !== undefined,
    helperText: touched[name] ? errors[name] : undefined,
  });

  const trimmedCivic = Object.fromEntries(
    Object.entries(civic).map(([k, v]) => [k, (v ?? "").trim()]),
  ) as unknown as CivicAddress;

  return (
    <EditDialog
      title={location ? "Edit Location" : "Create Location"}
      submitLabel={location ? "Update" : "Create"}
      pendingLabel={location ? "Updating…" : "Creating…"}
      failure={
        location
          ? "Could not update the location"
          : "Could not create the location"
      }
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          cell: cellOf(cell),
          latitude: Number(latitude),
          longitude: Number(longitude),
          radius_m: Number(radius),
          civic_address: civicSet ? trimmedCivic : null,
          civic_validated_at:
            validatedAt === "" ? null : `${validatedAt}T00:00:00Z`,
        })
      }
      onClose={onClose}
    >
      <CellFields cell={cell} onChange={setCell} />
      <Stack direction="row" spacing={2}>
        <TextField
          label="Latitude"
          value={latitude}
          onChange={(e) => setLatitude(e.target.value.trim())}
          {...field("latitude")}
        />
        <TextField
          label="Longitude"
          value={longitude}
          onChange={(e) => setLongitude(e.target.value.trim())}
          {...field("longitude")}
        />
      </Stack>
      <TextField
        label="Radius (m)"
        value={radius}
        onChange={(e) => setRadius(e.target.value.trim())}
        {...field("radius")}
        helperText={(touched.radius && errors.radius) || "At 90 % confidence."}
      />
      <Accordion disableGutters variant="outlined" defaultExpanded={civicSet}>
        <AccordionSummary expandIcon={<ExpandMoreIcon />}>
          <Typography>Civic Address</Typography>
        </AccordionSummary>
        <AccordionDetails>
          <Stack spacing={2}>
            {CIVIC_FIELDS.map(([key, name]) => (
              <TextField
                key={key}
                label={name}
                value={civic[key] ?? ""}
                onChange={(e) =>
                  setCivic((c) => ({ ...c, [key]: e.target.value }))
                }
                {...(key === "country" && field("country"))}
              />
            ))}
            <TextField
              type="date"
              label="Validated On"
              value={validatedAt}
              onChange={(e) => setValidatedAt(e.target.value)}
              slotProps={{ inputLabel: { shrink: true } }}
              {...field("validatedAt")}
              helperText={
                (touched.validatedAt && errors.validatedAt) ||
                "Only a validated civic address is sent to the PSAP."
              }
            />
          </Stack>
        </AccordionDetails>
      </Accordion>
    </EditDialog>
  );
}
