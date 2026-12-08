import { useState } from "react";
import { Alert, TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  type SIPMessageSettingsState,
  updateSIPMessageSettings,
} from "@/queries/sipMessages";
import { plural } from "@/utils/sipMessages";

const MIN_DAYS = 1;
const MAX_DAYS = 365;
const MIN_GB = 1;
const MAX_GB = 1000;

const within = (v: string, min: number, max: number) =>
  /^\d+$/.test(v) && Number(v) >= min && Number(v) <= max;

export default function EditSIPMessageSettingsDialog({
  settings,
  onClose,
}: {
  settings: SIPMessageSettingsState;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [days, setDays] = useState(String(settings.retention_days));
  const [size, setSize] = useState(String(settings.max_size_gb));

  const mutation = useMutation({
    mutationFn: updateSIPMessageSettings,
    onSuccess: (updated) => {
      queryClient.setQueryData(["sip-message-settings"], updated);
      showSnackbar("Retention updated successfully.", "success");
      onClose();
    },
  });

  const validDays = within(days, MIN_DAYS, MAX_DAYS);
  const validSize = within(size, MIN_GB, MAX_GB);
  const d = Number(days);
  const g = Number(size);
  const reduced = [
    validDays &&
      d < settings.retention_days &&
      `messages older than ${plural(d, "day")}`,
    validSize &&
      g < settings.max_size_gb &&
      `the oldest messages beyond ${g} GB`,
  ].filter((r) => typeof r === "string");

  return (
    <EditDialog
      title="Edit Retention"
      valid={validDays && validSize}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          enabled: settings.enabled,
          retention_days: d,
          max_size_gb: g,
        })
      }
      onClose={onClose}
    >
      {reduced.length > 0 && (
        <Alert severity="warning">
          This will permanently delete {reduced.join(" and ")}.
        </Alert>
      )}
      <TextField
        label="Retention Days"
        type="number"
        value={days}
        onChange={(e) => setDays(e.target.value)}
        error={!validDays}
        helperText={
          validDays
            ? "Messages older than this are deleted."
            : `A whole number of days, ${MIN_DAYS} to ${MAX_DAYS}.`
        }
        slotProps={{ htmlInput: { min: MIN_DAYS, max: MAX_DAYS, step: 1 } }}
        required
      />
      <TextField
        label="Maximum Size (GB)"
        type="number"
        value={size}
        onChange={(e) => setSize(e.target.value)}
        error={!validSize}
        helperText={
          validSize
            ? "The oldest messages are deleted first when it is reached."
            : `A whole number of GB, ${MIN_GB} to ${MAX_GB}.`
        }
        slotProps={{ htmlInput: { min: MIN_GB, max: MAX_GB, step: 1 } }}
        required
      />
    </EditDialog>
  );
}
