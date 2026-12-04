import createMockHost from "__mocks__/hostMock";

import { hostSearchMatcher } from "./helpers";

describe("hostSearchMatcher", () => {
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
    expect(hostSearchMatcher(searchText)(host)).toBe(true);
  });

  it("doesn't match text only in fields host search doesn't use", () => {
    expect(hostSearchMatcher("display only")(host)).toBe(false);
  });

  describe("with non-ASCII characters as wildcards", () => {
    const mac = createMockHost({
      hostname: "Mollys-MacBook-Pro.local",
      computer_name: "Molly's MacBook Pro",
      hardware_serial: "AB'CD",
    });

    it.each([
      ["a curly apostrophe for a straight one", "Molly’s", true],
      ["a left single quote, ignoring case", "molly‘s macbook", true],
      ["two characters where the name has one", "Molly’’s", false],
      ["a field other than hostname and computer name", "AB’CD", false],
      ["no ASCII character before it", "’s MacBook", false],
      ["a dot, which stays a dot", "Mollys.MacBook’", false],
    ])("%s (%s)", (_, searchText, expected) => {
      expect(hostSearchMatcher(searchText)(mac)).toBe(expected);
    });

    it("counts a Hangul syllable as one character, as the server does", () => {
      const korean = createMockHost({ computer_name: "Kim의 MacBook" });
      expect(hostSearchMatcher("Kim’ MacBook")(korean)).toBe(true);
    });
  });
});
