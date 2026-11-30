import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import Emergency from "@/pages/Emergency";
import type { Emergency as EmergencySettings } from "@/queries/emergency";
import { json, readOnlyAuth, renderWithClient, stubApi } from "@/test/render";

const defaults: EmergencySettings = {
  enabled: false,
  reason: "Emergency calls are not supported on this network",
  registration_expires: 3600,
  service_urns: [
    "urn:service:sos",
    "urn:service:sos.fire",
    "urn:service:sos.police",
  ],
  numbers: [
    { number: "112", service_urn: "urn:service:sos", action: "accept" },
    { number: "911", service_urn: "urn:service:sos", action: "accept" },
  ],
};

const serve = (emergency: EmergencySettings = defaults) => {
  const puts: unknown[] = [];

  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi({
        "/api/v1/emergency": (_url: URL, init?: RequestInit) => {
          if (init?.method === "PUT") {
            const body = JSON.parse(String(init.body));
            puts.push(body);
            return json(200, { result: body });
          }

          return json(200, { result: emergency });
        },
      }),
    ),
  );

  return puts;
};

const settingRows = () =>
  Array.from(
    screen
      .getByRole("table", { name: "Emergency settings" })
      .querySelectorAll(":scope > tbody > tr"),
  ).map((row) => [
    row.querySelector("td")?.textContent,
    row.querySelector("td")?.nextElementSibling?.textContent,
  ]);

const row = async (text: string) =>
  (await screen.findByText(text)).closest('[role="row"]') as HTMLElement;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Emergency", () => {
  it("shows the settings, numbers and service URNs", async () => {
    serve();

    renderWithClient(<Emergency />);

    expect(await row("911")).toHaveTextContent("911urn:service:sosAccept");
    expect(settingRows()).toEqual([
      ["Emergency Calls", "Off"],
      ["Reason", defaults.reason],
      ["Registration Lifetime", "3600 s"],
    ]);
    expect(
      screen.getByText(
        "Emergency calls are off: phones are asked to call another way.",
      ),
    ).toBeInTheDocument();
    expect(await row("urn:service:sos.police")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", {
        name: "Delete service URN urn:service:sos",
      }),
    ).not.toBeInTheDocument();
  });

  it("turns emergency calls on", async () => {
    const puts = serve();

    renderWithClient(<Emergency />);

    fireEvent.click(
      await screen.findByRole("button", { name: "Edit Emergency Calls" }),
    );
    fireEvent.click(screen.getByRole("switch", { name: "Emergency calls" }));
    fireEvent.click(screen.getByRole("button", { name: "Update" }));

    await waitFor(() => expect(puts).toEqual([{ ...defaults, enabled: true }]));
    await waitFor(() =>
      expect(settingRows()[0]).toEqual(["Emergency Calls", "On"]),
    );
  });

  it("creates a number", async () => {
    const puts = serve();

    renderWithClient(<Emergency />);

    fireEvent.click(
      await screen.findByRole("button", { name: "Create Number" }),
    );
    const dialog = screen.getByRole("dialog");
    const number = within(dialog).getByRole("textbox", { name: "Number" });

    fireEvent.change(number, { target: { value: "911" } });
    expect(
      within(dialog).getByText("Already an emergency number"),
    ).toBeInTheDocument();

    fireEvent.change(number, { target: { value: "999" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(puts).toEqual([
        {
          ...defaults,
          numbers: [
            ...defaults.numbers,
            { number: "999", service_urn: "urn:service:sos", action: "accept" },
          ],
        },
      ]),
    );
  });

  it("deletes a service URN", async () => {
    const puts = serve();

    renderWithClient(<Emergency />);

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Delete service URN urn:service:sos.fire",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(puts).toEqual([
        {
          ...defaults,
          service_urns: ["urn:service:sos", "urn:service:sos.police"],
        },
      ]),
    );
  });

  it("is read-only without the update permission", async () => {
    serve();

    renderWithClient(<Emergency />, readOnlyAuth);

    await row("911");
    expect(
      screen.queryByRole("button", { name: /^Create/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Edit/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Delete/ }),
    ).not.toBeInTheDocument();
  });
});
