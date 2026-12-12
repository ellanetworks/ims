import { useState } from "react";
import { TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import { mcpttKeys, type SignIn, updateSignIn } from "@/queries/mcptt";

export const REDIRECT_URI = "com.ellanetworks.mcptt:/oauth2redirect";
export const SCOPE = "3gpp:mc:ptt_service";

export function useUpdateSignIn(onDone: () => void) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  return useMutation({
    mutationFn: updateSignIn,
    onSuccess: (updated) => {
      queryClient.setQueryData(mcpttKeys.signIn, updated);
      void queryClient.invalidateQueries({ queryKey: mcpttKeys.registrations });
      showSnackbar("Sign-in updated successfully.", "success");
      onDone();
    },
  });
}

const splitIDs = (s: string) =>
  s
    .split(/[\s,]+/)
    .map((v) => v.trim())
    .filter((v) => v !== "");

export const missingToEnable = (s: SignIn) =>
  (
    [
      [s.issuer, "issuer URL"],
      [s.client_ids.length > 0, "client ID"],
      [s.audience, "audience"],
    ] as const
  )
    .filter(([v]) => !v)
    .map(([, label]) => label);

export default function EditSignInDialog({
  signIn,
  onClose,
}: {
  signIn: SignIn;
  onClose: () => void;
}) {
  const [issuer, setIssuer] = useState(signIn.issuer);
  const [clientIDs, setClientIDs] = useState(signIn.client_ids.join(", "));
  const [audience, setAudience] = useState(signIn.audience);
  const [caCertificate, setCACertificate] = useState(signIn.ca_certificate);
  const mutation = useUpdateSignIn(onClose);
  const ids = splitIDs(clientIDs);
  const required = (v: string | number) =>
    signIn.enabled && !v ? "Required" : undefined;

  const errors = {
    issuer:
      issuer.trim() !== "" && !/^https:\/\/[^\s]+$/.test(issuer.trim())
        ? "An https URL"
        : required(issuer.trim()),
    clientIDs: required(ids.length),
    audience: required(audience.trim()),
    caCertificate:
      caCertificate.trim() !== "" &&
      !caCertificate.includes("-----BEGIN CERTIFICATE-----")
        ? "A PEM certificate"
        : undefined,
  };
  const valid = Object.values(errors).every((e) => e === undefined);

  return (
    <EditDialog
      title="Edit Sign-in"
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({
          enabled: signIn.enabled,
          issuer: issuer.trim(),
          client_ids: ids,
          audience: audience.trim(),
          ca_certificate: caCertificate.trim(),
        })
      }
      onClose={onClose}
    >
      <TextField
        label="Issuer URL"
        value={issuer}
        onChange={(e) => setIssuer(e.target.value)}
        error={errors.issuer !== undefined}
        helperText={
          errors.issuer ?? "Such as https://idp.example.com/realms/mcx."
        }
        required={signIn.enabled}
      />
      <TextField
        label="Client IDs"
        value={clientIDs}
        onChange={(e) => setClientIDs(e.target.value)}
        error={errors.clientIDs !== undefined}
        helperText={
          errors.clientIDs ??
          "The MCPTT app's client at the identity provider. Separate several with commas."
        }
        required={signIn.enabled}
      />
      <TextField
        label="Audience"
        value={audience}
        onChange={(e) => setAudience(e.target.value)}
        error={errors.audience !== undefined}
        helperText={errors.audience ?? "The audience of the access tokens."}
        required={signIn.enabled}
      />
      <TextField
        label="CA certificate"
        value={caCertificate}
        onChange={(e) => setCACertificate(e.target.value)}
        error={errors.caCertificate !== undefined}
        helperText={
          errors.caCertificate ??
          "Optional. Only if a private CA signs the identity provider's certificate."
        }
        multiline
        minRows={2}
        maxRows={8}
        slotProps={{ htmlInput: { style: { fontFamily: "monospace" } } }}
      />
    </EditDialog>
  );
}
