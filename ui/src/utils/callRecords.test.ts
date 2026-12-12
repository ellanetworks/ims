import { describe, expect, it } from "vitest";
import { callRecord } from "@/test/fixtures";
import {
  calleeOf,
  callerOf,
  codecsText,
  dialledOf,
  formatDuration,
  shortParty,
} from "@/utils/callRecords";

describe("formatDuration", () => {
  it("shows minutes and seconds, then hours", () => {
    expect(formatDuration(0)).toBe("0:00");
    expect(formatDuration(65_400)).toBe("1:05");
    expect(formatDuration(3_723_000)).toBe("1:02:03");
  });
});

describe("codecsText", () => {
  it("shows each codec as its rtpmap encoding", () => {
    expect(
      codecsText([
        { media: "audio", encoding: "EVS", clock_rate: 16000, channels: 1 },
        { media: "audio", encoding: "opus", clock_rate: 48000, channels: 2 },
        { media: "video", encoding: "H264", clock_rate: 90000 },
      ]),
    ).toBe("EVS/16000, opus/48000/2, H264/90000");
  });

  it("is a dash without codecs", () => {
    expect(codecsText([])).toBe("—");
  });
});

describe("callerOf", () => {
  it("is the caller's number", () => {
    expect(callerOf(callRecord())).toBe("+15551230001");
  });

  it("falls back to the asserted identity, then the private identity", () => {
    expect(
      callerOf(callRecord({ calling_party: ["sip:alice@example.org"] })),
    ).toBe("sip:alice@example.org");
    expect(callerOf(callRecord({ calling_party: [] }))).toBe(
      "001010000000001@ims.mnc001.mcc001.3gppnetwork.org",
    );
  });
});

describe("calleeOf", () => {
  it("is the number the call was routed to, else the one dialled", () => {
    expect(calleeOf(callRecord())).toBe("+15551230002");
    expect(
      calleeOf(
        callRecord({ called_party: undefined, requested_party: "tel:999" }),
      ),
    ).toBe("tel:999");
  });
});

describe("dialledOf", () => {
  it("is the number, the digits of a local number, else the URI", () => {
    expect(dialledOf("tel:+15551230002")).toBe("+15551230002");
    expect(
      dialledOf(
        "tel:5551230002;phone-context=ims.mnc001.mcc001.3gppnetwork.org",
      ),
    ).toBe("5551230002");
    expect(dialledOf("sip:alice@example.org")).toBe("sip:alice@example.org");
  });
});

describe("shortParty", () => {
  it("keeps the user part of a SIP URI or an IMPI", () => {
    expect(
      shortParty("sip:001010000000003@ims.mnc001.mcc001.3gppnetwork.org"),
    ).toBe("001010000000003");
    expect(shortParty("sip:alice@example.com;transport=tcp")).toBe("alice");
    expect(
      shortParty("001010000000003@ims.mnc001.mcc001.3gppnetwork.org"),
    ).toBe("001010000000003");
    expect(shortParty("+15551230003")).toBe("+15551230003");
  });
});
