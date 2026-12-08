import { Box } from "@mui/material";
import type { SIPMessage } from "@/queries/sipMessages";
import { statusTextColor } from "@/utils/sipMessages";

export default function SIPMessageLabel({
  message,
}: {
  message: Pick<SIPMessage, "method" | "status" | "reason">;
}) {
  if (message.status === undefined) return <span>{message.method}</span>;

  return (
    <span>
      <Box
        component="span"
        sx={{ fontWeight: 600, color: statusTextColor(message.status) }}
      >
        {message.status}
        {message.reason ? ` ${message.reason}` : ""}
      </Box>
      <Box component="span" sx={{ color: "text.secondary" }}>
        {` · ${message.method}`}
      </Box>
    </span>
  );
}
