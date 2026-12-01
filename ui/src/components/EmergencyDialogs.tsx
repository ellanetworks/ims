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
  type ProviderIDSeries,
  updateEmergency,
} from "@/queries/emergency";

const NUMBER = /^\d{2,15}$/;
const URN = /^urn:service:sos(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$/;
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

export type EmergencySetting = "enabled" | "reason";

const settingTitles: Record<EmergencySetting, string> = {
  enabled: "Edit Emergency Calls",
  reason: "Edit Reason",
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
  const reasonError =
    reason.trim() === "" || reason.length > MAX_REASON
      ? `1 to ${MAX_REASON} characters`
      : undefined;
  const valid = setting !== "reason" || reasonError === undefined;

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
    </EditDialog>
  );
}

const LANGUAGE = /^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$/;
const CONTACT = /^(tel|sip):\S+$/;
const ID_SERIES: { value: ProviderIDSeries; label: string }[] = [
  { value: "", label: "Home domain" },
  { value: "NENA", label: "NENA Company ID" },
  { value: "EENA", label: "EENA" },
  { value: "domain", label: "Domain name" },
];

export function ProviderDialog({
  emergency,
  onClose,
}: {
  emergency: Emergency;
  onClose: () => void;
}) {
  const mutation = useEmergencyUpdate(
    "Provider updated successfully.",
    onClose,
  );
  const p = emergency.provider;
  const [name, setName] = useState(p?.name ?? "");
  const [contact, setContact] = useState(p?.contact ?? "");
  const [languages, setLanguages] = useState(
    (p?.languages ?? ["en"]).join(", "),
  );
  const [series, setSeries] = useState<ProviderIDSeries>(p?.id_series ?? "");
  const [id, setID] = useState(p?.id ?? "");
  const [touched, setTouched] = useState<Record<string, boolean>>({});

  const languageList = languages
    .split(",")
    .map((l) => l.trim())
    .filter((l) => l !== "");
  const errors: Record<string, string | undefined> = {
    name: name.trim() === "" ? "Required" : undefined,
    contact: CONTACT.test(contact) ? undefined : "A tel or sip URI",
    languages:
      languageList.length > 0 &&
      languageList.length <= 8 &&
      languageList.every((l) => LANGUAGE.test(l))
        ? undefined
        : "1 to 8 language tags, as in en, es",
    id: series !== "" && id.trim() === "" ? "Required" : undefined,
  };
  const field = (f: string) => ({
    onBlur: () => setTouched((t) => ({ ...t, [f]: true })),
    error: touched[f] === true && errors[f] !== undefined,
    helperText: touched[f] ? errors[f] : undefined,
  });

  return (
    <EditDialog
      title="Edit Provider"
      valid={Object.values(errors).every((e) => e === undefined)}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          ...emergency,
          provider: {
            name: name.trim(),
            contact,
            languages: languageList,
            id_series: series,
            id: series === "" ? "" : id.trim(),
          },
        })
      }
      onClose={onClose}
    >
      <TextField
        label="Name"
        value={name}
        onChange={(e) => setName(e.target.value)}
        {...field("name")}
      />
      <TextField
        label="Contact"
        value={contact}
        onChange={(e) => setContact(e.target.value.trim())}
        placeholder="tel:+15550100"
        {...field("contact")}
        helperText={
          (touched.contact && errors.contact) ||
          "Your 24/7 support line for PSAPs."
        }
      />
      <TextField
        label="Languages"
        value={languages}
        onChange={(e) => setLanguages(e.target.value)}
        {...field("languages")}
        helperText={
          (touched.languages && errors.languages) ||
          "Spoken at the contact, preferred first."
        }
      />
      <TextField
        select
        label="Identifier"
        value={series}
        onChange={(e) => setSeries(e.target.value as ProviderIDSeries)}
      >
        {ID_SERIES.map((s) => (
          <MenuItem key={s.value} value={s.value}>
            {s.label}
          </MenuItem>
        ))}
      </TextField>
      {series !== "" && (
        <TextField
          label="ID"
          value={id}
          onChange={(e) => setID(e.target.value)}
          placeholder={
            series === "NENA"
              ? "urn:nena:companyid:EXMPL"
              : series === "domain"
                ? "example.org"
                : ""
          }
          {...field("id")}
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
  const [touched, setTouched] = useState(number !== undefined);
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
        onBlur={() => setTouched(true)}
        placeholder="911"
        error={touched && numberError !== undefined}
        helperText={
          (touched && numberError) ||
          "Matched against the whole dialled number."
        }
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
  const [touched, setTouched] = useState(false);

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
        onBlur={() => setTouched(true)}
        error={touched && error !== undefined}
        helperText={
          (touched && error) || "For example urn:service:sos.ecall.manual."
        }
      />
    </EditDialog>
  );
}
