import { useState } from "react";
import { TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import OrderedPicker from "@/components/OrderedPicker";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  createSIPRoute,
  type SIPRoute,
  type SIPRouteParams,
  type SIPTrunk,
  updateSIPRoute,
} from "@/queries/sipTrunks";

const PREFIX = /^(\+[1-9]\d{0,14})?$/;

export default function SIPRouteDialog({
  route,
  trunks,
  onClose,
}: {
  route?: SIPRoute;
  trunks: SIPTrunk[];
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [prefix, setPrefix] = useState(route?.prefix ?? "");
  const [selected, setSelected] = useState<string[]>(route?.trunks ?? []);

  const mutation = useMutation({
    mutationFn: (params: SIPRouteParams) =>
      route ? updateSIPRoute(route.id, params) : createSIPRoute(params),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["sip-routes"] });
      showSnackbar(
        route ? "Route updated successfully." : "Route created successfully.",
        "success",
      );
      onClose();
    },
  });

  const prefixError = PREFIX.test(prefix)
    ? undefined
    : "+ and 1 to 15 digits, not starting with 0";
  const valid = prefixError === undefined && selected.length > 0;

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
      onSubmit={() => mutation.mutate({ prefix, trunks: selected })}
      onClose={onClose}
    >
      <TextField
        label="Prefix"
        value={prefix}
        onChange={(e) => setPrefix(e.target.value.trim())}
        placeholder="Default"
        error={prefixError !== undefined}
        helperText={prefixError}
        slotProps={{ inputLabel: { shrink: true } }}
      />
      <OrderedPicker
        id="route-trunks-label"
        label="Trunks"
        itemLabel="Trunk"
        required
        items={trunks}
        selected={selected}
        onChange={setSelected}
      />
    </EditDialog>
  );
}
