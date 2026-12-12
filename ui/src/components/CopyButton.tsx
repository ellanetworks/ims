import { useState } from "react";
import {
  Check as CheckIcon,
  ContentCopy as ContentCopyIcon,
} from "@mui/icons-material";
import IconAction from "@/components/IconAction";

export default function CopyButton({
  value,
  label,
}: {
  value: string;
  label: string;
}) {
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      setCopied(false);
    }
  };

  return (
    <IconAction
      size="small"
      onClick={copy}
      label={`Copy ${label}`}
      tooltip={copied ? "Copied" : `Copy ${label}`}
    >
      {copied ? (
        <CheckIcon fontSize="small" color="success" />
      ) : (
        <ContentCopyIcon fontSize="small" />
      )}
    </IconAction>
  );
}
