import type { ReactNode } from "react";
import { Drawer, Stack, Typography } from "@mui/material";
import { Link as RouterLink } from "react-router-dom";
import { Close as CloseIcon } from "@mui/icons-material";
import { reasonUnless } from "@/utils/permissions";
import ActionButton from "@/components/ActionButton";
import IconAction from "@/components/IconAction";
import CallOutcomeChip from "@/components/CallOutcomeChip";
import CopyButton from "@/components/CopyButton";
import DrawerSection from "@/components/DrawerSection";
import Fields from "@/components/Fields";
import { useAuth } from "@/contexts/AuthContext";
import type { CallRecord } from "@/queries/callRecords";
import {
  callerOf,
  calleeOf,
  codecsText,
  endedByLabels,
  formatDuration,
  dialledOf,
} from "@/utils/callRecords";
import { formatClock, formatDate, formatTimestamp } from "@/utils/dates";
import { mediaText } from "@/utils/labels";
import { subscriberOf } from "@/utils/registrations";

const identityRow = (party: string, impi?: string): [string, ReactNode] => {
  const subscriber = impi && subscriberOf(impi);
  return [
    `${party} ${subscriber && subscriber === impi ? "IMPI" : "IMSI"}`,
    subscriber ?? "—",
  ];
};

function Copyable({ value, label }: { value: string; label: string }) {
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

function CallRecordDetail({
  record,
  onClose,
}: {
  record: CallRecord;
  onClose: () => void;
}) {
  const auth = useAuth();
  const answered = record.outcome === "answered";

  const call: [string, ReactNode][] = [
    ["Outcome", <CallOutcomeChip key="outcome" record={record} />],
  ];
  if (!answered && record.sip_status !== undefined) {
    call.push(["SIP Status", String(record.sip_status)]);
  }
  call.push(
    ["Ended By", record.ended_by ? endedByLabels[record.ended_by] : "—"],
    ["Rang", record.alerted ? "Yes" : "No"],
    ["Media", mediaText(record.media)],
    ["Codecs", codecsText(record.codecs)],
    [
      "Duration",
      record.duration_ms !== undefined
        ? formatDuration(record.duration_ms)
        : "—",
    ],
  );

  const callee = calleeOf(record);
  const dialled = dialledOf(record.requested_party);
  const parties: [string, ReactNode][] = [
    ["Caller", callerOf(record)],
    identityRow("Caller", record.caller_impi),
    ["Callee", callee],
  ];
  if (dialled !== callee) {
    parties.push(["Dialled", dialled]);
  }
  parties.push(identityRow("Callee", record.callee_impi));

  const day = formatDate(record.requested_at);
  const at = (iso?: string) =>
    !iso
      ? "—"
      : formatDate(iso) === day
        ? formatClock(iso)
        : formatTimestamp(iso);
  const timeline: [string, ReactNode][] = [
    ["Date", day],
    ["Requested", at(record.requested_at)],
    [answered ? "Answered" : "Final Response", at(record.delivery_start_at)],
    ["Ended", at(record.delivery_end_at)],
  ];

  const emergency = record.emergency;
  const location = emergency?.location_method
    ? `${emergency.location_method}, ${emergency.location_uncertainty_m} m`
    : "None sent";

  const ids: [string, ReactNode][] = [
    ["ICID", <Copyable key="icid" value={record.icid} label="ICID" />],
    [
      "Call-ID",
      <Copyable key="call-id" value={record.session_id} label="Call-ID" />,
    ],
  ];

  return (
    <Stack
      spacing={3}
      sx={{ p: 3, "& dl": { gridTemplateColumns: "8.5rem 1fr" } }}
    >
      <Stack direction="row" sx={{ alignItems: "flex-start", gap: 1 }}>
        <Typography
          id="call-record-drawer-title"
          variant="h5"
          component="h2"
          sx={{ flexGrow: 1, overflowWrap: "anywhere" }}
        >
          {callerOf(record)} → {callee}
        </Typography>
        <IconAction label="Close" onClick={onClose}>
          <CloseIcon />
        </IconAction>
      </Stack>
      <DrawerSection id="call-title" title="Call">
        <Fields rows={call} />
      </DrawerSection>
      {emergency && (
        <DrawerSection id="emergency-title" title="Emergency">
          <Fields
            rows={[
              ["Service", emergency.service_urn],
              ["Cell", emergency.cell ?? "—"],
              ["Route", emergency.route ?? "—"],
              ["Location", location],
            ]}
          />
        </DrawerSection>
      )}
      <DrawerSection id="parties-title" title="Parties">
        <Fields rows={parties} />
      </DrawerSection>
      <DrawerSection id="timeline-title" title="Timeline">
        <Fields rows={timeline} />
      </DrawerSection>
      <DrawerSection id="identifiers-title" title="Identifiers">
        <Fields rows={ids} />
        <ActionButton
          reason={reasonUnless(auth.can("sip_message:read"))}
          component={RouterLink}
          to={`/calls/sip-messages?call_id=${encodeURIComponent(record.session_id)}&range=any`}
          size="small"
          sx={{ mt: 1 }}
        >
          Show SIP Messages
        </ActionButton>
      </DrawerSection>
    </Stack>
  );
}

export default function CallRecordDrawer({
  record,
  onClose,
}: {
  record: CallRecord | null;
  onClose: () => void;
}) {
  return (
    <Drawer
      anchor="right"
      open={record !== null}
      onClose={onClose}
      sx={{ zIndex: (theme) => theme.zIndex.modal }}
      slotProps={{
        paper: {
          sx: { width: { xs: "100%", sm: 520 } },
          "aria-labelledby": "call-record-drawer-title",
        },
      }}
    >
      {record && (
        <CallRecordDetail key={record.id} record={record} onClose={onClose} />
      )}
    </Drawer>
  );
}
