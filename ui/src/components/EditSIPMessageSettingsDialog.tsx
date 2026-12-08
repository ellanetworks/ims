import { useState } from "react";
import { Alert, TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  type SIPMessageSettings,
  updateSIPMessageSettings,
} from "@/queries/sipMessages";
import { plural } from "@/utils/sipMessages";

const MIN_DAYS = 1;
const MAX_DAYS = 365;

const within = (v: string, min: number, max: number) =>
  /^\d+$/.test(v) && Number(v) >= min && Number(v) <= max;

export default function EditSIPMessageSettingsDialog({
  settings,
  onClose,
}: {
  settings: SIPMessageSettings;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [days, setDays] = useState(String(settings.retention_days));

  const mutation = useMutation({
    mutationFn: updateSIPMessageSettings,
    onSuccess: (updated) => {
      queryClient.setQueryData(["sip-message-settings"], updated);
      showSnackbar("Retention updated successfully.", "success");
      onClose();
    },
  });

  const validDays = within(days, MIN_DAYS, MAX_DAYS);
  const d = Number(days);
  const reduced = validDays && d < settings.retention_days;

  return (
    <EditDialog
      title="Edit Retention"
      valid={validDays}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({ enabled: settings.enabled, retention_days: d })
      }
      onClose={onClose}
    >
      {reduced && (
        <Alert severity="warning">
          This will permanently delete messages older than {plural(d, "day")}.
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
    </EditDialog>
  );
}
