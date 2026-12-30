import {
  CUSTOM_HOST_VITAL_CRITERION,
  IDP_CUSTOM_ATTRIBUTE_CRITERION,
} from "interfaces/label";

import {
  buildCriterionOptionValue,
  buildIdpCustomAttributeOptionValue,
  getSelectedCriterionOptionValue,
  validateNewLabelFormData,
  parseCriterionOptionValue,
  getVitalValuePlaceholder,
  getCriterionHelpText,
  getIdpCustomAttributeOptionLabel,
} from "./helpers";

describe("NewLabelPage helpers", () => {
  describe("buildCriterionOptionValue / parseCriterionOptionValue", () => {
    it("encodes a custom host vital id into the option value", () => {
      expect(buildCriterionOptionValue(5)).toBe("custom_host_vital:5");
    });

    it("decodes a custom host vital option value back to vital + id", () => {
      expect(parseCriterionOptionValue("custom_host_vital:5")).toEqual({
        vital: CUSTOM_HOST_VITAL_CRITERION,
        customHostVitalId: 5,
      });
    });

    it("decodes an IdP option value with no custom id", () => {
      expect(parseCriterionOptionValue("end_user_idp_group")).toEqual({
        vital: "end_user_idp_group",
      });
      expect(parseCriterionOptionValue("end_user_idp_department")).toEqual({
        vital: "end_user_idp_department",
      });
    });

    it("round-trips any custom host vital id", () => {
      [1, 42, 1000, 999999].forEach((id) => {
        const parsed = parseCriterionOptionValue(buildCriterionOptionValue(id));
        expect(parsed.vital).toBe(CUSTOM_HOST_VITAL_CRITERION);
        expect(parsed.customHostVitalId).toBe(id);
      });
    });

    it("does not treat an IdP value as a custom vital", () => {
      const parsed = parseCriterionOptionValue("end_user_idp_group");
      expect(parsed.vital).toBe("end_user_idp_group");
      expect(parsed.customHostVitalId).toBeUndefined();
    });
  });

  describe("custom IdP attribute option values", () => {
    it("round-trips the attribute name, including one with a colon", () => {
      ["costCenter", "cost-center", "hr:cost center"].forEach((name) => {
        expect(
          parseCriterionOptionValue(buildIdpCustomAttributeOptionValue(name))
        ).toEqual({
          vital: IDP_CUSTOM_ATTRIBUTE_CRITERION,
          idpCustomAttribute: name,
        });
      });
    });

    it("selects the option that matches the form data", () => {
      expect(
        getSelectedCriterionOptionValue({
          vital: IDP_CUSTOM_ATTRIBUTE_CRITERION,
          idpCustomAttribute: "costCenter",
        })
      ).toBe("end_user_idp_custom_attribute:costCenter");
      expect(
        getSelectedCriterionOptionValue({
          vital: CUSTOM_HOST_VITAL_CRITERION,
          customHostVitalId: 5,
        })
      ).toBe("custom_host_vital:5");
      expect(
        getSelectedCriterionOptionValue({ vital: "end_user_idp_group" })
      ).toBe("end_user_idp_group");
    });

    it("is invalid without an attribute name", () => {
      const formData = {
        name: "Cost center 4410",
        description: "",
        type: "host_vitals" as const,
        labelQuery: "",
        platform: "" as const,
        vital: IDP_CUSTOM_ATTRIBUTE_CRITERION,
        vitalValue: "4410",
        targetedHosts: [],
      };
      expect(validateNewLabelFormData(formData).criteria?.isValid).toBe(false);
      expect(
        validateNewLabelFormData({
          ...formData,
          idpCustomAttribute: "costCenter",
        }).isValid
      ).toBe(true);
    });
  });

  describe("getVitalValuePlaceholder", () => {
    it("returns IdP-specific placeholders", () => {
      expect(getVitalValuePlaceholder("end_user_idp_group")).toBe("IT admins");
      expect(getVitalValuePlaceholder("end_user_idp_department")).toBe(
        "Engineering"
      );
    });

    it("returns a generic placeholder for custom host vitals", () => {
      expect(getVitalValuePlaceholder(CUSTOM_HOST_VITAL_CRITERION)).toBe(
        "Value"
      );
    });
  });

  describe("getIdpCustomAttributeOptionLabel", () => {
    it("qualifies an attribute named as a built-in criterion", () => {
      expect(getIdpCustomAttributeOptionLabel("costCenter")).toBe(
        "Identity provider (IdP) costCenter"
      );
      expect(getIdpCustomAttributeOptionLabel("department")).toBe(
        "Identity provider (IdP) department (custom attribute)"
      );
    });
  });

  describe("getCriterionHelpText", () => {
    it("is specific to the selected criterion", () => {
      expect(getCriterionHelpText("end_user_idp_group")).toBe(
        "Label criteria is based on the end user's IdP group."
      );
      expect(getCriterionHelpText("end_user_idp_department")).toBe(
        "Label criteria is based on the end user's IdP department."
      );
      expect(
        getCriterionHelpText(IDP_CUSTOM_ATTRIBUTE_CRITERION, "costCenter")
      ).toBe("Label criteria is based on the end user's IdP costCenter.");
      expect(
        getCriterionHelpText(IDP_CUSTOM_ATTRIBUTE_CRITERION, "Department")
      ).toBe(
        "Label criteria is based on the end user's IdP Department (custom attribute)."
      );
      expect(getCriterionHelpText(CUSTOM_HOST_VITAL_CRITERION)).toBe(
        "Label criteria is based on the selected custom host vital."
      );
    });
  });
});
