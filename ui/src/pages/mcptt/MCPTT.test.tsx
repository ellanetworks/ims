import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import PushToTalk from "@/pages/mcptt/PushToTalk";
import { alice, bob, fire, mcpttRoutes, mcpttStatus } from "@/test/mcptt";
import { authFor } from "@/contexts/AuthContext";
import { RoleID } from "@/queries/users";
import {
  json,
  readOnlyAuth,
  renderWithClient,
  stubApi,
  expectAllDisabled,
} from "@/test/render";

const serve = (...args: Parameters<typeof mcpttRoutes>) => {
  const fetch = vi.fn(stubApi(mcpttRoutes(...args)));
  vi.stubGlobal("fetch", fetch);
  return fetch;
};

const requests = (
  fetch: ReturnType<typeof serve>,
  method: string,
  path: string,
) =>
  fetch.mock.calls
    .filter(
      ([input, init]) =>
        init?.method === method &&
        new URL(String(input), "http://ims.test").pathname === path,
    )
    .map(([, init]) => JSON.parse(String(init?.body)));

const renderAt = (tab: string) =>
  renderWithClient(
    <MemoryRouter initialEntries={[`/ptt/${tab}`]}>
      <Routes>
        <Route path="/ptt/:tab" element={<PushToTalk />} />
      </Routes>
    </MemoryRouter>,
  );

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("MCPTT pages", () => {
  it("tell how to turn MCPTT on when the IMS runs none", async () => {
    serve({}, false);
    renderAt("users");

    expect(await screen.findByText("Push-to-talk is off")).toBeInTheDocument();
    expect(screen.getByText(/mcptt:/)).toBeInTheDocument();
  });

  it("say why the status of the MCPTT server could not be loaded", async () => {
    serve({
      "/api/v1/mcptt": () => json(500, { error: "database is locked" }),
    });
    renderAt("users");

    expect(
      await screen.findByText("Could not load the status: database is locked"),
    ).toBeInTheDocument();
  });

  it("hide every change from a Read Only user", async () => {
    serve();
    renderWithClient(
      <MemoryRouter initialEntries={["/ptt/users"]}>
        <Routes>
          <Route path="/ptt/:tab" element={<PushToTalk />} />
        </Routes>
      </MemoryRouter>,
      readOnlyAuth,
    );

    const grid = await screen.findByRole("grid", { name: "Users" });
    await within(grid).findByText("Alice");
    expectAllDisabled(screen.getAllByRole("button", { name: "Create User" }));
    expectAllDisabled(
      within(grid).getAllByRole("button", { name: /^(Edit|Delete) / }),
    );
  });

  it("list the users, their groups and whether they are online", async () => {
    serve();
    renderAt("users");

    const grid = await screen.findByRole("grid", { name: "Users" });
    await within(grid).findByText("Alice");

    const rows = within(grid).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).queryByText("alice")).not.toBeInTheDocument();
    expect(within(rows[0]).getByText("Fire")).toBeInTheDocument();
    await within(rows[0]).findByText("Online");
    expect(within(rows[1]).getByText("bob")).toBeInTheDocument();
    expect(within(rows[1]).getByText("Offline")).toBeInTheDocument();
  });

  it("list the clients, signed in or not", async () => {
    serve({
      "/api/v1/mcptt/unauthorised-registrations": () =>
        json(200, {
          result: {
            items: [
              {
                impu: "sip:mcptt-15551230003@ims.example.com",
                impus: ["sip:mcptt-15551230003@ims.example.com"],
                expires_at: "2026-12-12T10:00:00Z",
              },
            ],
            page: 1,
            per_page: 100,
            total_count: 1,
          },
        }),
    });
    renderAt("clients");

    const grid = await screen.findByRole("grid", { name: "Clients" });
    await within(grid).findByText("mcptt-15551230003@ims.example.com");

    const rows = within(grid).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("Alice")).toBeInTheDocument();
    expect(within(rows[0]).getByText("Signed in")).toBeInTheDocument();
    expect(
      within(rows[1]).getByText("mcptt-15551230003@ims.example.com"),
    ).toBeInTheDocument();
    expect(within(rows[1]).getByText("Not signed in")).toBeInTheDocument();
  });

  it("add a user of a name and a number", async () => {
    const fetch = serve({
      "/api/v1/mcptt/users": (_url, init) =>
        init?.method === "POST"
          ? json(201, { result: JSON.parse(String(init.body)) })
          : json(200, {
              result: {
                items: [alice, bob],
                page: 1,
                per_page: 100,
                total_count: 2,
              },
            }),
    });
    renderAt("users");

    await screen.findByText("Alice");
    fireEvent.click(await screen.findByRole("button", { name: "Create User" }));

    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value: "Carol" },
    });
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "MCPTT ID" }),
      { target: { value: "carol" } },
    );
    expect(
      await within(dialog).findByText("sip:carol@mcptt.example.com"),
    ).toBeInTheDocument();

    fireEvent.change(
      within(dialog).getByRole("combobox", { name: "IMS Identities" }),
      {
        target: { value: "15550000003" },
      },
    );
    expect(
      within(dialog).getByText(
        "Adds sip:mcptt-15550000003@ims.mnc001.mcc001.3gppnetwork.org",
      ),
    ).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(requests(fetch, "POST", "/api/v1/mcptt/users")).toEqual([
        {
          mcptt_id: "sip:carol@mcptt.example.com",
          alias: "Carol",
          impus: ["sip:mcptt-15550000003@ims.mnc001.mcc001.3gppnetwork.org"],
          implicit_affiliations: [],
        },
      ]),
    );
  });

  it("add a user without IMS Identities when sign-in is on", async () => {
    const fetch = serve({
      "/api/v1/mcptt/sign-in": () =>
        json(200, {
          result: {
            enabled: true,
            issuer: "https://idp.example.com",
            client_ids: ["ella-mcptt"],
            audience: "ella-ims",
            ca_certificate: "",
          },
        }),
      "/api/v1/mcptt/users": (_url, init) =>
        init?.method === "POST"
          ? json(201, { result: JSON.parse(String(init.body)) })
          : json(200, {
              result: {
                items: [alice],
                page: 1,
                per_page: 100,
                total_count: 1,
              },
            }),
    });
    renderAt("users");

    await screen.findByText("Alice");
    fireEvent.click(await screen.findByRole("button", { name: "Create User" }));

    const dialog = await screen.findByRole("dialog");
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "MCPTT ID" }),
      { target: { value: "carol" } },
    );
    const create = within(dialog).getByRole("button", { name: "Create" });
    await waitFor(() => expect(create).toBeEnabled());
    fireEvent.click(create);

    await waitFor(() =>
      expect(requests(fetch, "POST", "/api/v1/mcptt/users")).toEqual([
        {
          mcptt_id: "sip:carol@mcptt.example.com",
          alias: "",
          impus: [],
          implicit_affiliations: [],
        },
      ]),
    );
  });

  it("add a user of a number entered with Enter", async () => {
    const fetch = serve({
      "/api/v1/mcptt/users": (_url, init) =>
        init?.method === "POST"
          ? json(201, { result: JSON.parse(String(init.body)) })
          : json(200, {
              result: {
                items: [alice, bob],
                page: 1,
                per_page: 100,
                total_count: 2,
              },
            }),
    });
    renderAt("users");

    await screen.findByText("Alice");
    fireEvent.click(await screen.findByRole("button", { name: "Create User" }));

    const dialog = await screen.findByRole("dialog");
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "MCPTT ID" }),
      { target: { value: "carol" } },
    );

    const impus = within(dialog).getByRole("combobox", {
      name: "IMS Identities",
    });
    fireEvent.change(impus, { target: { value: "15550000003" } });
    fireEvent.keyDown(impus, { key: "Enter" });
    expect(
      await within(dialog).findByText(
        "sip:mcptt-15550000003@ims.mnc001.mcc001.3gppnetwork.org",
      ),
    ).toBeInTheDocument();
    expect(impus).toHaveValue("");

    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(requests(fetch, "POST", "/api/v1/mcptt/users")).toEqual([
        {
          mcptt_id: "sip:carol@mcptt.example.com",
          alias: "",
          impus: ["sip:mcptt-15550000003@ims.mnc001.mcc001.3gppnetwork.org"],
          implicit_affiliations: [],
        },
      ]),
    );
  });

  it("show a group's members without changing them", async () => {
    serve();
    renderAt("groups");

    fireEvent.click(await screen.findByText("Fire"));

    const drawer = await screen.findByRole("presentation");
    expect(within(drawer).getByText("Members (2)")).toBeInTheDocument();
    const members = within(drawer).getByRole("table", { name: "Members" });
    await within(members).findByText("Affiliated");
    const aliceRow = within(members).getByText("Alice").closest("tr")!;
    expect(within(aliceRow).getByText("Talk and listen")).toBeInTheDocument();
    expect(within(aliceRow).getByText("Always")).toBeInTheDocument();
    const bobRow = within(members).getByText("bob").closest("tr")!;
    expect(within(bobRow).getByText("On request")).toBeInTheDocument();
    expect(within(drawer).queryByRole("switch")).not.toBeInTheDocument();
    expect(
      within(drawer).queryByRole("button", { name: /Remove|Edit|Add/ }),
    ).not.toBeInTheDocument();
  });

  it("change a group's members and save them at once", async () => {
    const memberPath = (id: string) =>
      `/api/v1/mcptt/groups/${encodeURIComponent(fire.group_id)}/members/${encodeURIComponent(id)}`;
    const fetch = serve({
      [memberPath(bob.mcptt_id)]: () => json(200, { result: fire }),
      [memberPath(alice.mcptt_id)]: () => json(200, { result: fire }),
    });
    renderAt("groups");

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Manage the members of Fire",
      }),
    );

    const dialog = await screen.findByRole("dialog", {
      name: "Members of Fire (2)",
    });
    const save = within(dialog).getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();

    fireEvent.click(
      within(dialog).getByRole("switch", { name: "bob always affiliated" }),
    );
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Remove Alice" }),
    );
    fireEvent.mouseDown(within(dialog).getByRole("combobox", { name: "User" }));
    expect(
      await screen.findByRole("option", { name: "Alice" }),
    ).toBeInTheDocument();
    expect(requests(fetch, "PUT", memberPath(bob.mcptt_id))).toEqual([]);
    expect(screen.getAllByRole("dialog")).toHaveLength(1);

    fireEvent.click(save);

    await waitFor(() =>
      expect(requests(fetch, "PUT", memberPath(bob.mcptt_id))).toEqual([
        { mcptt_id: bob.mcptt_id, recvonly: false, implicit_affiliation: true },
      ]),
    );
    expect(
      fetch.mock.calls.some(
        ([url, init]) =>
          String(url).endsWith(memberPath(alice.mcptt_id)) &&
          (init as RequestInit | undefined)?.method === "DELETE",
      ),
    ).toBe(true);
  });

  it("keep a group without a hang time on the default when editing it", async () => {
    const groupPath = `/api/v1/mcptt/groups/${encodeURIComponent(fire.group_id)}`;
    const fetch = serve({ [groupPath]: () => json(200, { result: fire }) });
    renderAt("groups");

    fireEvent.click(await screen.findByRole("button", { name: "Edit Fire" }));

    const dialog = await screen.findByRole("dialog");
    const hang = within(dialog).getByRole("textbox", { name: "Hang Time" });
    expect(hang).toHaveValue("");
    expect(hang).toHaveAttribute("placeholder", "30");
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value: "Fire Brigade" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Update" }));

    await waitFor(() =>
      expect(requests(fetch, "PUT", groupPath)).toEqual([
        {
          group_id: fire.group_id,
          display_name: "Fire Brigade",
          maximum_duration_ms: 600000,
          release_on_initiator_leave: false,
          members: fire.members.map(({ mcptt_id, recvonly }) => ({
            mcptt_id,
            recvonly,
          })),
        },
      ]),
    );
  });

  it("show the group calls and who talks", async () => {
    serve();
    renderAt("calls");

    const grid = await screen.findByRole("grid", { name: "Group calls" });
    await within(grid).findByText("Fire");
    expect(within(grid).getByText(/^Alice · /)).toBeInTheDocument();
    expect(within(grid).getByText("1 of 2")).toBeInTheDocument();
  });

  it("show the server name to enter in the HSS", async () => {
    serve();
    renderAt("settings");

    const table = await screen.findByRole("table", {
      name: "This MCPTT server",
    });
    expect(table).toHaveTextContent(mcpttStatus.name);
    expect(
      await screen.findByRole("table", { name: "Service" }),
    ).toHaveTextContent("30 s (default)");
  });

  it("edit each setting in a dialog of its own", async () => {
    const fetch = serve({
      "/api/v1/mcptt/service-configuration": (_url, init) =>
        json(200, {
          result:
            init?.method === "PUT"
              ? JSON.parse(String(init.body))
              : { domain: "mcptt.example.com" },
        }),
    });
    renderAt("settings");

    await screen.findByText("30 s (default)");
    fireEvent.click(
      screen.getByRole("button", { name: "Edit Talk Time Limit" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getAllByRole("textbox")).toHaveLength(1);
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "Talk Time Limit" }),
      { target: { value: "15" } },
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Update" }));

    await waitFor(() =>
      expect(
        requests(fetch, "PUT", "/api/v1/mcptt/service-configuration"),
      ).toEqual([
        { domain: "mcptt.example.com", transmit_time_limit_ms: 15000 },
      ]),
    );
  });

  it("set up and enable sign-in", async () => {
    let stored = {
      enabled: false,
      issuer: "",
      client_ids: [] as string[],
      audience: "",
      ca_certificate: "",
    };
    const fetch = serve({
      "/api/v1/mcptt/sign-in": (_url, init) => {
        if (init?.method === "PUT") stored = JSON.parse(String(init.body));
        return json(200, { result: stored });
      },
    });
    renderAt("settings");

    const table = await screen.findByRole("table", { name: "Sign-in" });
    await waitFor(() =>
      expect(table).toHaveTextContent("com.ellanetworks.mcptt:/oauth2redirect"),
    );
    expect(screen.getByRole("switch", { name: "Enabled" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Edit sign-in" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "Issuer URL" }),
      { target: { value: "https://idp.example.com/realms/mcx" } },
    );
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "Client IDs" }),
      { target: { value: "ella-mcptt, dispatch" } },
    );
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "Audience" }),
      { target: { value: "ella-ims" } },
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Update" }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );

    const enabled = screen.getByRole("switch", { name: "Enabled" });
    await waitFor(() => expect(enabled).toBeEnabled());
    fireEvent.click(enabled);
    fireEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", {
        name: "Enable",
      }),
    );

    await waitFor(() =>
      expect(requests(fetch, "PUT", "/api/v1/mcptt/sign-in")).toEqual([
        {
          enabled: false,
          issuer: "https://idp.example.com/realms/mcx",
          client_ids: ["ella-mcptt", "dispatch"],
          audience: "ella-ims",
          ca_certificate: "",
        },
        {
          enabled: true,
          issuer: "https://idp.example.com/realms/mcx",
          client_ids: ["ella-mcptt", "dispatch"],
          audience: "ella-ims",
          ca_certificate: "",
        },
      ]),
    );
  });

  it("leave sign-in to admins", async () => {
    serve();
    renderWithClient(
      <MemoryRouter initialEntries={["/ptt/settings"]}>
        <Routes>
          <Route path="/ptt/:tab" element={<PushToTalk />} />
        </Routes>
      </MemoryRouter>,
      authFor("nm@example.com", RoleID.NetworkManager),
    );

    await screen.findByRole("switch", { name: "Enabled" });
    expect(
      await screen.findByRole("button", { name: "Edit Talk Time Limit" }),
    ).toBeInTheDocument();
    expectAllDisabled(screen.getAllByRole("button", { name: "Edit sign-in" }));
    expect(screen.getByRole("switch", { name: "Enabled" })).toBeDisabled();
  });

  it("keep each tab at its path", async () => {
    serve();
    renderAt("groups");

    const tabs = await screen.findByRole("tablist", { name: "Push-to-talk" });
    expect(
      within(tabs)
        .getAllByRole("tab")
        .map((t) => t.getAttribute("href")),
    ).toEqual([
      "/ptt/groups",
      "/ptt/users",
      "/ptt/clients",
      "/ptt/calls",
      "/ptt/settings",
    ]);
  });

  it("go to the groups of an unknown tab", async () => {
    serve();
    renderAt("nope");

    expect(
      await screen.findByRole("tab", { name: /Groups/, selected: true }),
    ).toBeInTheDocument();
  });
});
