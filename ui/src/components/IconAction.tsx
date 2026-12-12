import { IconButton, Tooltip, type IconButtonProps } from "@mui/material";

export default function IconAction({
  label,
  tooltip,
  reason,
  disabled,
  ...props
}: Omit<IconButtonProps, "aria-label"> & {
  label: string;
  tooltip?: string;
  reason?: string;
}) {
  return (
    <Tooltip title={reason ? `${label}: ${reason}` : (tooltip ?? label)} arrow>
      <span style={{ display: "inline-flex" }}>
        <IconButton
          aria-label={label}
          disabled={disabled || reason !== undefined}
          {...props}
        />
      </span>
    </Tooltip>
  );
}
