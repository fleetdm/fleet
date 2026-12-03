import createMockHost from "__mocks__/hostMock";

import { hostMatchesSearch } from "./helpers";

describe("hostMatchesSearch", () => {
  const host = createMockHost({
    hostname: "Café-MacBook",
    computer_name: "Office laptop",
    uuid: "09b244f8-0000-0000-b5cc-791a15f11073",
    hardware_serial: "C02XK1ABJG5H",
    primary_ip: "172.23.0.3",
    public_ip: "203.0.113.7",
    display_name: "Display only",
  });

  it.each([
    ["hostname", "macbook"],
    ["hostname, ignoring accents", "cafe"],
    ["hostname, with accents", "CAFÉ"],
    ["computer name", "office"],
    ["uuid", "b5cc-791a"],
    ["serial", "k1ab"],
    ["primary IP", "23.0.3"],
    ["public IP", "113.7"],
  ])("matches on the %s", (_, searchText) => {
    expect(hostMatchesSearch(host, searchText)).toBe(true);
  });

  it("doesn't match text only in fields host search doesn't use", () => {
    expect(hostMatchesSearch(host, "display only")).toBe(false);
  });
});
