import type { ReactNode } from "react";
import { Alert, Divider, Drawer, Stack, Typography } from "@mui/material";
import { Close as CloseIcon, Mic as MicIcon } from "@mui/icons-material";
import IconAction from "@/components/IconAction";
import CopyButton from "@/components/CopyButton";
import DetailTable from "@/components/DetailTable";
import DrawerSection from "@/components/DrawerSection";
import Fields from "@/components/Fields";
import AffiliationChip from "@/components/mcptt/AffiliationChip";
import type { Affiliation, Group, GroupCall, MCPTTUser } from "@/queries/mcptt";
import {
  affiliationLabel,
  formatDuration,
  formatElapsed,
  groupLabel,
  roleLabel,
  sameIdentity,
  userLabel,
} from "@/utils/mcptt";

function GroupDetail({
  group,
  users,
  affiliations,
  call,
  domain,
  onClose,
}: {
  group: Group;
  users: MCPTTUser[];
  affiliations: Affiliation[];
  call?: GroupCall;
  domain: string;
  onClose: () => void;
}) {
  const nameOf = (id: string) => {
    const u = users.find((x) => sameIdentity(x.mcptt_id, id));
    return u ? userLabel(u, domain) : id;
  };
  const own = affiliations.filter((a) =>
    sameIdentity(a.group_id, group.group_id),
  );

  const rows: [string, ReactNode][] = [
    [
      "Group ID",
      <Stack
        key="id"
        direction="row"
        sx={{ alignItems: "center", justifyContent: "space-between", gap: 0.5 }}
      >
        <span>{group.group_id}</span>
        <CopyButton value={group.group_id} label="Group ID" />
      </Stack>,
    ],
    ["Maximum Duration", formatDuration(group.maximum_duration_ms)],
    [
      "Hang Time",
      group.hang_timer_ms === undefined
        ? "30 s (default)"
        : formatDuration(group.hang_timer_ms),
    ],
    [
      "Initiator Leaves",
      group.release_on_initiator_leave ? "The call ends" : "The call goes on",
    ],
  ];

  return (
    <Stack
      spacing={3}
      sx={{ p: 3, "& dl": { gridTemplateColumns: "10.5rem 1fr" } }}
    >
      <Stack direction="row" sx={{ alignItems: "flex-start", gap: 1 }}>
        <Typography
          id="group-drawer-title"
          variant="h5"
          component="h2"
          sx={{ flexGrow: 1, overflowWrap: "anywhere" }}
        >
          {groupLabel(group, domain)}
        </Typography>
        <IconAction label="Close" onClick={onClose}>
          <CloseIcon />
        </IconAction>
      </Stack>
      <Divider />
      {call && (
        <Alert severity="success" icon={<MicIcon />}>
          {call.talker
            ? `${nameOf(call.talker.mcptt_id)} is talking (${formatElapsed(call.talker.since)}).`
            : "A call is in progress; nobody is talking."}{" "}
          {call.participants.filter((p) => p.state === "joined").length} joined.
        </Alert>
      )}
      <DrawerSection id="group-title" title="Group">
        <Fields rows={rows} />
      </DrawerSection>
      <DrawerSection
        id="group-members-title"
        title={`Members (${group.members.length})`}
      >
        <DetailTable
          label="Members"
          rows={group.members}
          rowKey={(m) => m.mcptt_id}
          empty="No members yet."
          columns={[
            { header: "Member", cell: (m) => nameOf(m.mcptt_id) },
            { header: "Role", cell: (m) => roleLabel(m.recvonly) },
            {
              header: "Affiliation",
              cell: (m) => affiliationLabel(m.implicit_affiliation),
            },
            {
              header: "Status",
              cell: (m) => (
                <AffiliationChip
                  affiliations={own.filter((a) =>
                    sameIdentity(a.mcptt_id, m.mcptt_id),
                  )}
                />
              ),
            },
          ]}
        />
      </DrawerSection>
    </Stack>
  );
}

export default function GroupDrawer(props: {
  group: Group | null;
  users: MCPTTUser[];
  affiliations: Affiliation[];
  call?: GroupCall;
  domain: string;
  onClose: () => void;
}) {
  const { group, onClose } = props;

  return (
    <Drawer
      anchor="right"
      open={group !== null}
      onClose={onClose}
      sx={{ zIndex: (theme) => theme.zIndex.modal }}
      slotProps={{
        paper: {
          sx: { width: { xs: "100%", sm: 640 } },
          "aria-labelledby": "group-drawer-title",
        },
      }}
    >
      {group && <GroupDetail key={group.group_id} {...props} group={group} />}
    </Drawer>
  );
}
