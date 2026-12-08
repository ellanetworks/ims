import { Box, Tooltip, useTheme } from "@mui/material";
import { East as EastIcon, West as WestIcon } from "@mui/icons-material";
import type { SIPMessageDirection } from "@/queries/sipMessages";

export const directionLabels: Record<SIPMessageDirection, string> = {
  received: "Received",
  sent: "Sent",
};

export function DirectionIcon({
  direction,
}: {
  direction: SIPMessageDirection;
}) {
  const theme = useTheme();
  const Icon = direction === "sent" ? EastIcon : WestIcon;
  const color =
    direction === "received"
      ? theme.palette.success.main
      : theme.palette.info.main;

  return (
    <Icon
      fontSize="small"
      sx={{ color, display: "block" }}
      aria-label={directionLabels[direction]}
    />
  );
}

export default function DirectionCell({
  direction,
}: {
  direction: SIPMessageDirection;
}) {
  return (
    <Tooltip title={directionLabels[direction]}>
      <Box
        sx={{
          width: "100%",
          height: "100%",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          lineHeight: 0,
        }}
      >
        <DirectionIcon direction={direction} />
      </Box>
    </Tooltip>
  );
}
