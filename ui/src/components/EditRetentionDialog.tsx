import { useState } from "react";
import { Alert, TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import {
  type CallRecordRetention,
  updateCallRecordRetention,
} from "@/queries/callRecords";
import { useSnackbar } from "@/contexts/SnackbarContext";

const MIN_DAYS = 1;
const MAX_DAYS = 3650;

const validDays = (v: string) =>
  /^\d+$/.test(v) && Number(v) >= MIN_DAYS && Number(v) <= MAX_DAYS;

const plural = (n: number) => `${n} day${n === 1 ? "" : "s"}`;

export default function EditRetentionDialog({
  retention,
  onClose,
}: {
  retention: CallRecordRetention;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [days, setDays] = useState(String(retention.days));
  const [emergencyDays, setEmergencyDays] = useState(
    String(retention.emergency_days),
  );

  const mutation = useMutation({
    mutationFn: updateCallRecordRetention,
    onSuccess: (updated) => {
      queryClient.setQueryData(["call-record-retention"], updated);
      showSnackbar("Retention updated successfully.", "success");
      onClose();
    },
  });

  const n = Number(days);
  const e = Number(emergencyDays);
  const validCalls = validDays(days);
  const validEmergency = validDays(emergencyDays);
  const reduced = [
    validCalls && n < retention.days && `call records older than ${plural(n)}`,
    validEmergency &&
      e < retention.emergency_days &&
      `emergency call records older than ${plural(e)}`,
  ].filter((r) => typeof r === "string");

  return (
    <EditDialog
      title="Edit Retention"
      valid={validCalls && validEmergency}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() => mutation.mutate({ days: n, emergency_days: e })}
      onClose={onClose}
    >
      {reduced.length > 0 && (
        <Alert severity="warning">
          This will permanently delete {reduced.join(" and ")}.
        </Alert>
      )}
      <TextField
        label="Days"
        type="number"
        value={days}
        onChange={(ev) => setDays(ev.target.value)}
        error={!validCalls}
        helperText={
          validCalls
            ? "Call records older than this are deleted."
            : `A whole number of days, ${MIN_DAYS} to ${MAX_DAYS}.`
        }
        slotProps={{ htmlInput: { min: MIN_DAYS, max: MAX_DAYS, step: 1 } }}
        required
      />
      <TextField
        label="Emergency Call Days"
        type="number"
        value={emergencyDays}
        onChange={(ev) => setEmergencyDays(ev.target.value)}
        error={!validEmergency}
        helperText={
          validEmergency
            ? "Emergency call records older than this are deleted. A US mobile operator must keep them at least 730 days."
            : `A whole number of days, ${MIN_DAYS} to ${MAX_DAYS}.`
        }
        slotProps={{ htmlInput: { min: MIN_DAYS, max: MAX_DAYS, step: 1 } }}
        required
      />
    </EditDialog>
  );
}
