import type { ReactNode } from "react";
import { Box, Drawer, IconButton, Stack, Typography } from "@mui/material";
import { Close as CloseIcon } from "@mui/icons-material";
import type { UseQueryResult } from "@tanstack/react-query";
import CopyButton from "@/components/CopyButton";
import DrawerSection from "@/components/DrawerSection";
import Fields from "@/components/Fields";
import { DirectionIcon, directionLabels } from "@/components/SIPDirection";
import QueryAlert from "@/components/QueryAlert";
import SIPMessageLabel from "@/components/SIPMessageLabel";
import type { SIPMessage, SIPMessageDetail } from "@/queries/sipMessages";
import { formatDate } from "@/utils/dates";
import {
  formatBytes,
  formatPreciseClock,
  peerOf,
  roleLabels,
} from "@/utils/sipMessages";

function Copyable({ value, label }: { value?: string; label: string }) {
  if (!value) return <>—</>;
  return (
    <Stack
      direction="row"
      sx={{ alignItems: "center", justifyContent: "space-between", gap: 0.5 }}
    >
      <span>{value}</span>
      <CopyButton value={value} label={label} />
    </Stack>
  );
}

const headerLine = (line: string, i: number) => {
  const colon = line.indexOf(":");
  if (colon <= 0 || /^\s/.test(line)) return <div key={i}>{line}</div>;
  return (
    <div key={i}>
      <Box component="span" sx={{ color: "primary.main", fontWeight: 600 }}>
        {line.slice(0, colon)}
      </Box>
      {line.slice(colon)}
    </div>
  );
};

function RawMessage({ raw }: { raw: string }) {
  const end = raw.indexOf("\r\n\r\n");
  const head = end < 0 ? raw : raw.slice(0, end);
  const body = end < 0 ? "" : raw.slice(end + 4);
  const [start, ...headers] = head.split("\r\n");

  return (
    <Box sx={{ position: "relative" }}>
      <Box sx={{ position: "absolute", top: 4, right: 4 }}>
        <CopyButton value={raw} label="raw message" />
      </Box>
      <Box
        aria-label="Raw message"
        sx={{
          fontFamily:
            'ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace',
          fontSize: "0.8125rem",
          p: 1.5,
          pr: 5,
          bgcolor: "action.hover",
          borderRadius: 1,
          whiteSpace: "pre-wrap",
          overflowWrap: "anywhere",
        }}
      >
        <Box sx={{ fontWeight: 600 }}>{start}</Box>
        {headers.map(headerLine)}
        {body && <Box sx={{ mt: 2 }}>{body}</Box>}
      </Box>
    </Box>
  );
}

function SIPMessageView({
  message,
  detail,
  onClose,
}: {
  message: SIPMessage;
  detail: UseQueryResult<SIPMessageDetail>;
  onClose: () => void;
}) {
  const ims = `${roleLabels[message.role]} (${message.local})`;
  const peer = message.trunk_name
    ? `${message.trunk_name} (${message.remote})`
    : message.remote;
  const summary: [string, ReactNode][] = [
    [
      "Time",
      `${formatDate(message.timestamp)} ${formatPreciseClock(message.timestamp)}`,
    ],
    ["Function", ims],
    ["Direction", directionLabels[message.direction]],
    ["Peer", peer],
    ["Interface", message.interface ?? "—"],
    ["Transport", message.transport.toUpperCase()],
  ];
  if (message.trunk_id) {
    summary.push(["Trunk", message.trunk_name ?? message.trunk_id]);
  }
  summary.push(["Size", formatBytes(message.size)]);

  const ids: [string, ReactNode][] = [
    [
      "Call-ID",
      <Copyable key="call-id" value={message.call_id} label="Call-ID" />,
    ],
    ["ICID", <Copyable key="icid" value={message.icid} label="ICID" />],
    ["IMPI", message.impi ?? "—"],
    ["From", message.from ?? "—"],
    ["To", message.to ?? "—"],
  ];
  if (message.request_uri) ids.push(["Request-URI", message.request_uri]);
  if (message.asserted) ids.push(["Asserted Identity", message.asserted]);

  return (
    <Stack
      spacing={3}
      sx={{ p: 3, "& dl": { gridTemplateColumns: "8.5rem 1fr" } }}
    >
      <Stack direction="row" sx={{ alignItems: "flex-start", gap: 1 }}>
        <Stack sx={{ flexGrow: 1, gap: 0.5, minWidth: 0 }}>
          <Typography
            id="sip-message-drawer-title"
            variant="h5"
            component="h2"
            sx={{ overflowWrap: "anywhere" }}
          >
            <SIPMessageLabel message={message} />
          </Typography>
          <Stack
            direction="row"
            sx={{ alignItems: "center", gap: 1, color: "text.secondary" }}
          >
            <Typography variant="body2">{roleLabels[message.role]}</Typography>
            <DirectionIcon direction={message.direction} />
            <Typography variant="body2">{peerOf(message)}</Typography>
          </Stack>
        </Stack>
        <IconButton aria-label="Close" onClick={onClose}>
          <CloseIcon />
        </IconButton>
      </Stack>
      <DrawerSection id="sip-summary-title" title="Summary">
        <Fields rows={summary} />
      </DrawerSection>
      <DrawerSection id="sip-identifiers-title" title="Identifiers">
        <Fields rows={ids} />
      </DrawerSection>
      <DrawerSection id="sip-message-title" title="Message">
        <QueryAlert query={detail} subject="SIP message" />
        {detail.data ? (
          <RawMessage raw={detail.data.raw} />
        ) : (
          !detail.isError && (
            <Typography variant="body2" color="textSecondary">
              Loading…
            </Typography>
          )
        )}
      </DrawerSection>
    </Stack>
  );
}

export default function SIPMessageDrawer({
  message,
  detail,
  onClose,
}: {
  message: SIPMessage | null;
  detail: UseQueryResult<SIPMessageDetail>;
  onClose: () => void;
}) {
  return (
    <Drawer
      anchor="right"
      open={message !== null}
      onClose={onClose}
      sx={{ zIndex: (theme) => theme.zIndex.modal }}
      slotProps={{
        paper: {
          sx: { width: { xs: "100%", sm: 720 } },
          "aria-labelledby": "sip-message-drawer-title",
        },
      }}
    >
      {message && (
        <SIPMessageView
          key={message.id}
          message={message}
          detail={detail}
          onClose={onClose}
        />
      )}
    </Drawer>
  );
}
