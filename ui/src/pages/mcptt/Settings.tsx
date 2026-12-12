import { useState } from "react";
import {
  Box,
  FormControlLabel,
  Skeleton,
  Switch,
  Tooltip,
  Typography,
} from "@mui/material";
import { NOT_ALLOWED, reasonUnless } from "@/utils/permissions";
import ActionButton from "@/components/ActionButton";
import ConfirmDialog from "@/components/ConfirmDialog";
import DomainName from "@/components/DomainName";
import SectionHeader from "@/components/SectionHeader";
import QueryAlert from "@/components/QueryAlert";
import SettingsTable from "@/components/SettingsTable";
import { useAuth } from "@/contexts/AuthContext";
import {
  DEFAULT_TRANSMIT_TIME_LIMIT_MS,
  EditDomainDialog,
  EditTalkTimeDialog,
} from "@/components/mcptt/EditServiceConfigurationDialog";
import EditSignInDialog, {
  missingToEnable,
  REDIRECT_URI,
  SCOPE,
  useUpdateSignIn,
} from "@/components/mcptt/EditSignInDialog";
import { errorMessage, useSnackbar } from "@/contexts/SnackbarContext";
import { useMCPTTSettings, useMCPTTSignIn } from "@/hooks/useMCPTT";
import type { MCPTTStatus } from "@/queries/mcptt";
import { formatDuration } from "@/utils/mcptt";

function Section({
  id,
  title,
  description,
  first,
}: {
  id: string;
  title: string;
  description: string;
  first?: boolean;
}) {
  return (
    <Box sx={{ mt: first ? 0 : 4, mb: 2 }}>
      <Typography id={id} variant="h6" component="h2">
        {title}
      </Typography>
      <Typography variant="body2" color="text.secondary">
        {description}
      </Typography>
    </Box>
  );
}

const orNone = (value: string) => value || "None";

function SignInSection() {
  const [editing, setEditing] = useState<"edit" | "toggle" | null>(null);
  const editable = useAuth().can("mcptt:update_sign_in");
  const { showSnackbar } = useSnackbar();
  const signIn = useMCPTTSignIn();
  const s = signIn.data;
  const toggle = useUpdateSignIn(() => setEditing(null));
  const missing = s ? missingToEnable(s) : [];
  const blocked = s !== undefined && !s.enabled && missing.length > 0;

  return (
    <>
      <SectionHeader
        id="sign-in-title"
        title="Sign-in"
        description="Users sign in to the MCPTT app through your identity provider."
      >
        <ActionButton
          reason={reasonUnless(editable)}
          variant="contained"
          color="success"
          disabled={!s}
          aria-label="Edit sign-in"
          onClick={() => setEditing("edit")}
        >
          Edit
        </ActionButton>
      </SectionHeader>
      <QueryAlert query={signIn} subject="sign-in settings" />
      <Box sx={{ mb: 2 }}>
        {s ? (
          <Tooltip
            describeChild
            title={
              !editable
                ? NOT_ALLOWED
                : blocked
                  ? `Missing: ${missing.join(", ")}.`
                  : ""
            }
          >
            <FormControlLabel
              control={
                <Switch
                  checked={s.enabled}
                  disabled={!editable || blocked || toggle.isPending}
                  onChange={() => setEditing("toggle")}
                />
              }
              label="Enabled"
            />
          </Tooltip>
        ) : (
          <Skeleton variant="text" width={160} />
        )}
      </Box>
      <SettingsTable
        label="Sign-in"
        loading={signIn.isPending}
        rows={[
          {
            label: "Issuer URL",
            help: "The identity provider.",
            value: s && orNone(s.issuer),
          },
          {
            label: "Client IDs",
            help: "The MCPTT app's clients at the identity provider.",
            value: s && orNone(s.client_ids.join(", ")),
          },
          {
            label: "Audience",
            help: "The audience of the access tokens.",
            value: s && orNone(s.audience),
          },
          {
            label: "CA certificate",
            help: "Trusted for the identity provider, instead of the system's.",
            value: s && (s.ca_certificate ? "Custom" : "System"),
          },
          {
            label: "Redirect URI",
            help: "Register it for the app's client at the identity provider.",
            value: REDIRECT_URI,
            copy: { value: REDIRECT_URI, label: "the redirect URI" },
          },
          {
            label: "Scope",
            help: "The scope the app asks for.",
            value: SCOPE,
            copy: { value: SCOPE, label: "the scope" },
          },
        ]}
      />
      {editing === "edit" && s && (
        <EditSignInDialog signIn={s} onClose={() => setEditing(null)} />
      )}
      {editing === "toggle" && s && (
        <ConfirmDialog
          title={s.enabled ? "Disable Sign-in" : "Enable Sign-in"}
          description={
            s.enabled
              ? "Users without IMS Identities can no longer use push-to-talk."
              : "Every phone must sign in again."
          }
          confirmLabel={s.enabled ? "Disable" : "Enable"}
          confirmColor={s.enabled ? "error" : "success"}
          pending={toggle.isPending}
          onConfirm={() =>
            toggle.mutate(
              { ...s, enabled: !s.enabled },
              {
                onError: (error) => {
                  setEditing(null);
                  showSnackbar(
                    `Failed to update sign-in: ${errorMessage(error)}`,
                    "error",
                  );
                },
              },
            )
          }
          onClose={() => setEditing(null)}
        />
      )}
    </>
  );
}

export function SettingsTab({ status }: { status: MCPTTStatus }) {
  const [editing, setEditing] = useState<"domain" | "talk-time" | null>(null);
  const editable = useAuth().can("mcptt:update");
  const { config, homeDomain } = useMCPTTSettings();
  const c = config.data;

  return (
    <>
      <Section
        id="server-title"
        title="This MCPTT Server"
        description="In your HSS, add an application server of this name, and the MCPTT filter criteria to your subscribers' profiles. In Ella Core, use the MCPTT preset."
        first
      />
      <SettingsTable
        label="This MCPTT server"
        loading={false}
        rows={[
          {
            label: "Server Name",
            help: "The application server's name in your HSS and its filter criteria.",
            value: <DomainName name={status.name} />,
            copy: { value: status.name, label: "Server Name" },
          },
          {
            label: "Participating PSI",
            help: "Where phones send their MCPTT requests. Phones default to it.",
            value: <DomainName name={status.participating_psi} />,
            copy: {
              value: status.participating_psi,
              label: "Participating PSI",
            },
          },
        ]}
      />

      <Section
        id="service-title"
        title="Service"
        description="Your organisation's push-to-talk service, for all its users and groups."
      />
      <QueryAlert query={config} subject="service configuration" />
      <SettingsTable
        label="Service"
        loading={config.isPending}
        rows={[
          {
            label: "Organisation Domain",
            help: "The domain of your MCPTT IDs and group IDs. Default: the home domain.",
            value: c && <DomainName name={c.domain} />,
            onEdit: editable ? () => setEditing("domain") : undefined,
            editReason: reasonUnless(editable),
          },
          {
            label: "Talk Time Limit",
            help: "How long one may talk at a time.",
            value:
              c &&
              (c.transmit_time_limit_ms === undefined
                ? `${formatDuration(DEFAULT_TRANSMIT_TIME_LIMIT_MS)} (default)`
                : formatDuration(c.transmit_time_limit_ms)),
            onEdit: editable ? () => setEditing("talk-time") : undefined,
            editReason: reasonUnless(editable),
          },
        ]}
      />
      {editing === "domain" && c && (
        <EditDomainDialog
          config={c}
          homeDomain={homeDomain}
          onClose={() => setEditing(null)}
        />
      )}
      {editing === "talk-time" && c && (
        <EditTalkTimeDialog config={c} onClose={() => setEditing(null)} />
      )}
      <SignInSection />
    </>
  );
}
