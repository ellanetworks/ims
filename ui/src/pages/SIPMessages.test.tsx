import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import SIPMessages from "@/pages/SIPMessages";
import type { SIPMessage, SIPMessageDetail } from "@/queries/sipMessages";
import { json, readOnlyAuth, renderWithClient, stubApi } from "@/test/render";

const invite: SIPMessage = {
  id: 1,
  timestamp: "2026-12-07T12:00:00.123Z",
  direction: "received",
  role: "pcscf",
  interface: "Gm",
  transport: "udp",
  local: "10.0.0.5:5060",
  remote: "10.45.0.3:5060",
  method: "INVITE",
  call_id: "f81d4fae-7dec-11d0-a765-00a0c91e6bf6@biloxi.com",
  icid: "icid-1",
  from: "sip:+15551230001@ims.example.org",
  to: "tel:+15551230002",
  request_uri: "tel:+15551230002",
  impi: "001010000000001@ims.mnc001.mcc001.3gppnetwork.org",
  size: 812,
};

const busy: SIPMessage = {
  id: 2,
  timestamp: "2026-12-07T12:00:01.456Z",
  direction: "sent",
  role: "ibcf",
  transport: "tcp",
  local: "10.0.0.5:5090",
  remote: "203.0.113.9:5060",
  trunk_id: "t1",
  trunk_name: "Telnyx",
  method: "INVITE",
  status: 486,
  reason: "Busy Here",
  call_id: "call-2",
  size: 402,
};

const detail: SIPMessageDetail = {
  ...invite,
  raw: "INVITE tel:+15551230002 SIP/2.0\r\nCall-ID: call-1\r\n\r\nv=0\r\n",
};

const serve = () => {
  const urls: string[] = [];
  const deletes: number[] = [];

  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi({
        "/api/v1/sip-messages": (url, init) => {
          if (init?.method === "DELETE") {
            deletes.push(1);
            return json(200, { result: { deleted: 2 } });
          }
          urls.push(url.search);
          return json(200, {
            result: {
              items: [busy, invite],
              page: 1,
              per_page: 50,
              total_count: 2,
            },
          });
        },
        "/api/v1/sip-messages/1": () => json(200, { result: detail }),
        "/api/v1/sip-messages/settings": () =>
          json(200, {
            result: {
              enabled: true,
              retention_days: 1,
              max_size_gb: 10,
              node: { id: "n1", name: "ims-1" },
              status: {
                stored_bytes: 1536,
                throttled: false,
                dropped_total: 0,
              },
            },
          }),
      }),
    ),
  );

  return { urls, deletes };
};

const renderPage = (path = "/calls/sip-messages", auth = undefined) =>
  renderWithClient(
    <MemoryRouter initialEntries={[path]}>
      <SIPMessages />
    </MemoryRouter>,
    auth,
  );

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("SIPMessages", () => {
  it("lists the messages with their function, direction and peer", async () => {
    const { urls } = serve();

    renderPage();

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: /SIP Messages$/,
      }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Calls" })).toHaveAttribute(
      "href",
      "/calls",
    );
    await screen.findByText("Telnyx");
    const rowOf = (text: string) =>
      screen.getAllByText(text)[0].closest('[role="row"]') as HTMLElement;
    const row = (text: string) =>
      within(
        screen.getAllByText(text)[0].closest('[role="row"]') as HTMLElement,
      )
        .getAllByRole("gridcell")
        .map((cell) => cell.textContent);
    expect(row("10.45.0.3:5060").slice(1, 6)).toEqual([
      "P-CSCF",
      "",
      "10.45.0.3:5060",
      "INVITE",
      "",
    ]);
    expect(row("Telnyx").slice(1, 6)).toEqual([
      "IBCF",
      "",
      "Telnyx",
      "INVITE",
      "486",
    ]);
    expect(
      within(rowOf("10.45.0.3:5060")).getAllByLabelText("Received").length,
    ).toBeGreaterThan(0);
    expect(
      within(rowOf("10.45.0.3:5060")).getByText("f81d4fae"),
    ).toBeInTheDocument();
    expect(
      within(rowOf("Telnyx")).getAllByLabelText("Sent").length,
    ).toBeGreaterThan(0);
    expect(
      screen.getByRole("switch", { name: "store SIP messages" }),
    ).toBeChecked();
    expect(await screen.findByText("1 day")).toBeInTheDocument();
    expect(screen.queryByText("1.5 KB")).toBeNull();

    const q = new URLSearchParams(urls.at(-1));
    expect(q.get("per_page")).toBe("50");
    expect(q.get("start")).not.toBeNull();
  });

  it("maps the filters to the query", async () => {
    const { urls } = serve();

    renderPage("/calls/sip-messages?search=call-2&status=4xx&role=ibcf");

    await screen.findByText("Telnyx");
    const q = new URLSearchParams(urls.at(-1));
    expect(q.get("search")).toBe("call-2");
    expect(q.get("status")).toBe("4xx");
    expect(q.get("role")).toBe("ibcf");
    expect(screen.getByLabelText("Search")).toHaveValue("call-2");
  });

  it("filters by an exact Call-ID until the chip is removed", async () => {
    const { urls } = serve();

    renderPage(
      `/calls/sip-messages?call_id=${encodeURIComponent(invite.call_id)}&range=any`,
    );

    const chip = await screen.findByText("Call-ID: f81d4fae");
    expect(new URLSearchParams(urls.at(-1)).get("call_id")).toBe(
      invite.call_id,
    );

    const del = chip.parentElement?.querySelector("svg");
    if (!del) throw new Error("no delete icon");
    fireEvent.click(del);

    await waitFor(() =>
      expect(new URLSearchParams(urls.at(-1)).get("call_id")).toBeNull(),
    );
    expect(screen.queryByText("Call-ID: f81d4fae")).toBeNull();
  });

  it("shows the raw message", async () => {
    serve();

    renderPage();

    fireEvent.click(await screen.findByText("10.45.0.3:5060"));

    const drawer = await screen.findByRole("dialog");
    await waitFor(() =>
      expect(within(drawer).getByLabelText("Raw message").textContent).toBe(
        "INVITE tel:+15551230002 SIP/2.0Call-ID: call-1v=0\r\n",
      ),
    );
    expect(
      within(drawer).getByText(
        "f81d4fae-7dec-11d0-a765-00a0c91e6bf6@biloxi.com",
      ),
    ).toBeInTheDocument();
    expect(within(drawer).queryByRole("tab")).toBeNull();
    expect(
      within(drawer).queryByRole("button", { name: /Show every message/ }),
    ).toBeNull();
  });

  it("clears the messages after a confirmation", async () => {
    const { deletes } = serve();

    renderPage();

    await screen.findByText("Telnyx");
    fireEvent.click(screen.getByRole("button", { name: "Clear All" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear All" }));

    await waitFor(() => expect(deletes).toHaveLength(1));
    expect(await screen.findByText("Deleted 2 messages.")).toBeInTheDocument();
  });

  it("hides clearing and editing from those who cannot", async () => {
    serve();

    renderPage("/calls/sip-messages", readOnlyAuth as never);

    await screen.findByText("Telnyx");
    expect(screen.queryByRole("button", { name: "Clear All" })).toBeNull();
    expect(
      screen.queryByRole("button", { name: "edit SIP message retention" }),
    ).toBeNull();
    expect(
      await screen.findByRole("switch", { name: "store SIP messages" }),
    ).toBeDisabled();
  });
});
