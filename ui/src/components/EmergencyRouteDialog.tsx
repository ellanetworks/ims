import { useState } from "react";
import { MenuItem, TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import CellFields, {
  cellInput,
  cellOf,
  cellValid,
} from "@/components/CellFields";
import EditDialog from "@/components/EditDialog";
import OrderedPicker from "@/components/OrderedPicker";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  createEmergencyRoute,
  type EmergencyRequestURI,
  type EmergencyRoute,
  type EmergencyRouteParams,
  updateEmergencyRoute,
} from "@/queries/emergency";
import type { SIPTrunk } from "@/queries/sipTrunks";

const MAX_NAME = 64;
const NUMBER = /^\+?\d{1,15}$/;

export default function EmergencyRouteDialog({
  route,
  trunks,
  onClose,
}: {
  route?: EmergencyRoute;
  trunks: SIPTrunk[];
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [name, setName] = useState(route?.name ?? "");
  const [covers, setCovers] = useState<"default" | "cell">(
    route?.cell ? "cell" : "default",
  );
  const [cell, setCell] = useState(() => cellInput(route?.cell ?? null));
  const [selected, setSelected] = useState<string[]>(route?.trunks ?? []);
  const [requestURI, setRequestURI] = useState<EmergencyRequestURI>(
    route?.request_uri ?? "urn",
  );
  const [number, setNumber] = useState(route?.number ?? "");
  const [touched, setTouched] = useState<Record<string, boolean>>({});

  const mutation = useMutation({
    mutationFn: (params: EmergencyRouteParams) =>
      route
        ? updateEmergencyRoute(route.id, params)
        : createEmergencyRoute(params),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["emergency-routes"] });
      showSnackbar(
        route ? "Route updated successfully." : "Route created successfully.",
        "success",
      );
      onClose();
    },
  });

  const nameError =
    name.trim() === "" || name.trim().length > MAX_NAME
      ? `1 to ${MAX_NAME} characters`
      : undefined;
  const numberError =
    requestURI === "number" && !NUMBER.test(number)
      ? "1 to 15 digits, optionally after +"
      : undefined;
  const valid =
    nameError === undefined &&
    numberError === undefined &&
    (covers === "default" || cellValid(cell)) &&
    selected.length > 0;

  const blur = (f: string) => () => setTouched((t) => ({ ...t, [f]: true }));

  return (
    <EditDialog
      title={route ? "Edit Route" : "Create Route"}
      submitLabel={route ? "Update" : "Create"}
      pendingLabel={route ? "Updating…" : "Creating…"}
      failure={
        route ? "Could not update the route" : "Could not create the route"
      }
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          name: name.trim(),
          cell: covers === "cell" ? cellOf(cell) : null,
          trunks: selected,
          request_uri: requestURI,
          number: requestURI === "number" ? number : "",
        })
      }
      onClose={onClose}
    >
      <TextField
        label="Name"
        value={name}
        onChange={(e) => setName(e.target.value)}
        onBlur={blur("name")}
        error={touched.name === true && nameError !== undefined}
        helperText={touched.name ? nameError : undefined}
      />
      <TextField
        select
        label="Covers"
        value={covers}
        onChange={(e) => setCovers(e.target.value as "default" | "cell")}
        helperText="The default route takes the calls of every cell without a route."
      >
        <MenuItem value="default">Default</MenuItem>
        <MenuItem value="cell">Cell</MenuItem>
      </TextField>
      {covers === "cell" && <CellFields cell={cell} onChange={setCell} />}
      <OrderedPicker
        id="emergency-route-trunks-label"
        label="Trunks"
        itemLabel="Trunk"
        required
        items={trunks}
        selected={selected}
        onChange={setSelected}
        helperText="Only emergency trunks are listed."
      />
      <TextField
        select
        label="Request-URI"
        value={requestURI}
        onChange={(e) => setRequestURI(e.target.value as EmergencyRequestURI)}
        helperText={
          requestURI === "urn"
            ? "The service URN, for PSAPs and ESInets that route on it."
            : "The PSAP's number, for carriers that route on a number."
        }
      >
        <MenuItem value="urn">Service URN</MenuItem>
        <MenuItem value="number">PSAP number</MenuItem>
      </TextField>
      {requestURI === "number" && (
        <TextField
          label="PSAP Number"
          value={number}
          onChange={(e) => setNumber(e.target.value.trim())}
          onBlur={blur("number")}
          error={touched.number === true && numberError !== undefined}
          helperText={touched.number ? numberError : undefined}
        />
      )}
    </EditDialog>
  );
}
