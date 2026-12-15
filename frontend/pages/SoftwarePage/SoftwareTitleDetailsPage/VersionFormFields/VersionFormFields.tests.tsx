import { IOS_CONFIG_SCAFFOLD } from "pages/SoftwarePage/helpers";

import {
  DEFAULT_VERSION_FORM_DATA,
  EMPTY_JSON_SCAFFOLD,
  EMPTY_XML_SCAFFOLD,
  getEmptyConfigScaffold,
  validateVersionForm,
} from "./VersionFormFields";

const configError = (configuration: string, platform: string) =>
  validateVersionForm(
    { ...DEFAULT_VERSION_FORM_DATA, name: "Production", configuration },
    () => true,
    platform
  ).configuration;

describe("getEmptyConfigScaffold", () => {
  it.each([
    ["ios", IOS_CONFIG_SCAFFOLD],
    ["ipados", IOS_CONFIG_SCAFFOLD],
    ["tvos", EMPTY_XML_SCAFFOLD],
    ["android", EMPTY_JSON_SCAFFOLD],
  ])("returns the %s scaffold", (platform, scaffold) => {
    expect(getEmptyConfigScaffold(platform)).toBe(scaffold);
  });
});

describe("validateVersionForm configuration", () => {
  it.each(["ios", "ipados"])("accepts the %s scaffold", (platform) => {
    expect(configError(IOS_CONFIG_SCAFFOLD, platform)).toBeUndefined();
  });

  it.each(["ios", "ipados"])("asks for valid XML on %s", (platform) => {
    expect(configError("<dict><key>k</key>", platform)).toBe("Enter valid XML");
  });

  it("asks for a <dict> root on iOS", () => {
    expect(configError("<array/>", "ios")).toBe(
      "Enter a configuration with a <dict> root"
    );
  });

  it("leaves tvOS XML to the server", () => {
    expect(configError("<array/>", "tvos")).toBeUndefined();
  });

  it("asks for valid JSON on Android", () => {
    expect(configError("{ invalid", "android")).toBe("Enter valid JSON");
  });
});
