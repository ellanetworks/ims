import { useState } from "react";
import { FormControlLabel, MenuItem, Switch, TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  actionLabels,
  type Emergency,
  type EmergencyAction,
  type EmergencyNumber,
  updateEmergency,
} from "@/queries/emergency";

const NUMBER = /^\d{2,15}$/;
const URN = /^urn:service:sos(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$/;
const MIN_LIFETIME = 300;
const MAX_LIFETIME = 86400;
const MAX_REASON = 200;

function useEmergencyUpdate(success: string, onClose: () => void) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();

  return useMutation({
    mutationFn: updateEmergency,
    onSuccess: (updated) => {
      queryClient.setQueryData(["emergency"], updated);
      showSnackbar(success, "success");
      onClose();
    },
  });
}

export type EmergencySetting = "enabled" | "reason" | "registration_expires";

const settingTitles: Record<EmergencySetting, string> = {
  enabled: "Edit Emergency Calls",
  reason: "Edit Reason",
  registration_expires: "Edit Registration Lifetime",
};

export function EmergencySettingDialog({
  emergency,
  setting,
  onClose,
}: {
  emergency: Emergency;
  setting: EmergencySetting;
  onClose: () => void;
}) {
  const mutation = useEmergencyUpdate(
    "Emergency settings updated successfully.",
    onClose,
  );
  const [enabled, setEnabled] = useState(emergency.enabled);
  const [reason, setReason] = useState(emergency.reason);
  const [lifetime, setLifetime] = useState(
    String(emergency.registration_expires),
  );

  const seconds = Number(lifetime);
  const reasonError =
    reason.trim() === "" || reason.length > MAX_REASON
      ? `1 to ${MAX_REASON} characters`
      : undefined;
  const lifetimeError =
    Number.isInteger(seconds) &&
    seconds >= MIN_LIFETIME &&
    seconds <= MAX_LIFETIME
      ? undefined
      : `${MIN_LIFETIME} to ${MAX_LIFETIME} seconds`;
  const valid =
    (setting !== "reason" || reasonError === undefined) &&
    (setting !== "registration_expires" || lifetimeError === undefined);

  return (
    <EditDialog
      title={settingTitles[setting]}
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          ...emergency,
          enabled,
          reason: reason.trim(),
          registration_expires: seconds,
        })
      }
      onClose={onClose}
    >
      {setting === "enabled" && (
        <FormControlLabel
          label="Emergency calls"
          control={
            <Switch
              checked={enabled}
              onChange={(e) => setEnabled(e.target.checked)}
            />
          }
        />
      )}
      {setting === "reason" && (
        <TextField
          label="Reason"
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          error={reasonError !== undefined}
          helperText={
            reasonError ??
            "Shown to the phone in the 380 (Alternative Service) answer."
          }
        />
      )}
      {setting === "registration_expires" && (
        <TextField
          label="Registration Lifetime"
          value={lifetime}
          onChange={(e) => setLifetime(e.target.value.trim())}
          error={lifetimeError !== undefined}
          helperText={lifetimeError ?? "In seconds."}
        />
      )}
    </EditDialog>
  );
}

export function EmergencyNumberDialog({
  emergency,
  number,
  onClose,
}: {
  emergency: Emergency;
  number?: EmergencyNumber;
  onClose: () => void;
}) {
  const mutation = useEmergencyUpdate(
    number ? "Number updated successfully." : "Number created successfully.",
    onClose,
  );
  const [digits, setDigits] = useState(number?.number ?? "");
  const [urn, setURN] = useState(
    number?.service_urn ?? emergency.service_urns[0],
  );
  const [action, setAction] = useState<EmergencyAction>(
    number?.action ?? "accept",
  );

  const taken = emergency.numbers.some(
    (n) => n.number === digits && n.number !== number?.number,
  );
  const numberError = !NUMBER.test(digits)
    ? "2 to 15 digits"
    : taken
      ? "Already an emergency number"
      : undefined;

  const next: EmergencyNumber = { number: digits, service_urn: urn, action };
  const numbers = number
    ? emergency.numbers.map((n) => (n.number === number.number ? next : n))
    : [...emergency.numbers, next];

  return (
    <EditDialog
      title={number ? "Edit Number" : "Create Number"}
      submitLabel={number ? "Update" : "Create"}
      pendingLabel={number ? "Updating…" : "Creating…"}
      failure={
        number ? "Could not update the number" : "Could not create the number"
      }
      valid={numberError === undefined}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() => mutation.mutate({ ...emergency, numbers })}
      onClose={onClose}
    >
      <TextField
        label="Number"
        value={digits}
        onChange={(e) => setDigits(e.target.value.trim())}
        placeholder="911"
        error={numberError !== undefined}
        helperText={numberError ?? "Matched against the whole dialled number."}
      />
      <TextField
        select
        label="Service URN"
        value={urn}
        onChange={(e) => setURN(e.target.value)}
        helperText="The emergency service the number calls."
      >
        {emergency.service_urns.map((u) => (
          <MenuItem key={u} value={u}>
            {u}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        select
        label="Action"
        value={action}
        onChange={(e) => setAction(e.target.value as EmergencyAction)}
        helperText={
          action === "accept"
            ? "Handled as an emergency call."
            : "Answered with a 380 (Alternative Service) that asks the phone to call again as an emergency call."
        }
      >
        {(Object.keys(actionLabels) as EmergencyAction[]).map((a) => (
          <MenuItem key={a} value={a}>
            {actionLabels[a]}
          </MenuItem>
        ))}
      </TextField>
    </EditDialog>
  );
}

export function EmergencyURNDialog({
  emergency,
  onClose,
}: {
  emergency: Emergency;
  onClose: () => void;
}) {
  const mutation = useEmergencyUpdate(
    "Service URN created successfully.",
    onClose,
  );
  const [urn, setURN] = useState("urn:service:sos.");

  const error = !URN.test(urn)
    ? "urn:service:sos followed by lowercase sub-services"
    : emergency.service_urns.includes(urn)
      ? "Already a service URN"
      : undefined;

  return (
    <EditDialog
      title="Create Service URN"
      submitLabel="Create"
      pendingLabel="Creating…"
      failure="Could not create the service URN"
      valid={error === undefined}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          ...emergency,
          service_urns: [...emergency.service_urns, urn],
        })
      }
      onClose={onClose}
    >
      <TextField
        label="Service URN"
        value={urn}
        onChange={(e) => setURN(e.target.value.trim())}
        error={error !== undefined}
        helperText={error ?? "For example urn:service:sos.ecall.manual."}
      />
    </EditDialog>
  );
}
