import {
  CUSTOM_HOST_VITAL_CRITERION,
  IDP_CUSTOM_ATTRIBUTE_CRITERION,
  LabelHostVitalsCriterion,
} from "interfaces/label";

import { INewLabelFormData } from "./NewLabelPage";

// The criteria dropdown needs a single string per option, but custom host
// vitals all share the `custom_host_vital` criterion value, so the definition
// id is encoded into the option value and decoded on selection.
export const buildCriterionOptionValue = (customHostVitalId: number) =>
  `${CUSTOM_HOST_VITAL_CRITERION}:${customHostVitalId}`;

// Custom IdP attributes share one criterion value too, so the attribute name
// is encoded the same way.
export const buildIdpCustomAttributeOptionValue = (name: string) =>
  `${IDP_CUSTOM_ATTRIBUTE_CRITERION}:${name}`;

export const parseCriterionOptionValue = (
  optionValue: string
): {
  vital: LabelHostVitalsCriterion;
  customHostVitalId?: number;
  idpCustomAttribute?: string;
} => {
  if (optionValue.startsWith(`${IDP_CUSTOM_ATTRIBUTE_CRITERION}:`)) {
    return {
      vital: IDP_CUSTOM_ATTRIBUTE_CRITERION,
      // Sliced, not split, so the name is kept whole whatever it contains.
      idpCustomAttribute:
        optionValue.slice(IDP_CUSTOM_ATTRIBUTE_CRITERION.length + 1) ||
        undefined,
    };
  }
  if (optionValue.startsWith(`${CUSTOM_HOST_VITAL_CRITERION}:`)) {
    // Guard against a malformed/missing id: an unparseable value would become
    // NaN, later pass `!= null`, and serialize to `null` in the request body.
    const parsedId = Number(optionValue.split(":")[1]);
    return {
      vital: CUSTOM_HOST_VITAL_CRITERION,
      customHostVitalId: Number.isFinite(parsedId) ? parsedId : undefined,
    };
  }
  return { vital: optionValue as LabelHostVitalsCriterion };
};

export const getSelectedCriterionOptionValue = ({
  vital,
  customHostVitalId,
  idpCustomAttribute,
}: Pick<
  INewLabelFormData,
  "vital" | "customHostVitalId" | "idpCustomAttribute"
>): string => {
  if (vital === CUSTOM_HOST_VITAL_CRITERION && customHostVitalId != null) {
    return buildCriterionOptionValue(customHostVitalId);
  }
  if (vital === IDP_CUSTOM_ATTRIBUTE_CRITERION && idpCustomAttribute) {
    return buildIdpCustomAttributeOptionValue(idpCustomAttribute);
  }
  return vital;
};

export const getVitalValuePlaceholder = (vital: LabelHostVitalsCriterion) => {
  if (vital === "end_user_idp_group") {
    return "IT admins";
  }
  if (vital === "end_user_idp_department") {
    return "Engineering";
  }
  return "Value";
};

// A custom IdP attribute can have the name of a built-in criterion, so it's
// qualified to tell the two apart.
const getIdpCustomAttributeDisplayName = (name?: string) =>
  ["group", "department"].includes(name?.toLowerCase() ?? "")
    ? `${name} (custom attribute)`
    : name;

export const getIdpCustomAttributeOptionLabel = (name: string) =>
  `Identity provider (IdP) ${getIdpCustomAttributeDisplayName(name)}`;

export const getCriterionHelpText = (
  vital: LabelHostVitalsCriterion,
  idpCustomAttribute?: string
) => {
  if (vital === IDP_CUSTOM_ATTRIBUTE_CRITERION) {
    return `Label criteria is based on the end user's IdP ${getIdpCustomAttributeDisplayName(
      idpCustomAttribute
    )}.`;
  }
  if (vital === "end_user_idp_group") {
    return "Label criteria is based on the end user's IdP group.";
  }
  if (vital === "end_user_idp_department") {
    return "Label criteria is based on the end user's IdP department.";
  }
  return "Label criteria is based on the selected custom host vital.";
};

export interface INewLabelFormValidation {
  isValid: boolean;
  name?: { isValid: boolean; message?: string };
  labelQuery?: { isValid: boolean; message?: string };
  criteria?: { isValid: boolean; message?: string };
}

type IMessageFunc = (formData: INewLabelFormData) => string;
type IValidationMessage = string | IMessageFunc;
type IFormValidationKey = keyof Pick<
  INewLabelFormData,
  "name" | "labelQuery" | "vitalValue"
>;

interface IValidation {
  name: string;
  isValid: (
    formData: INewLabelFormData,
    validations?: INewLabelFormValidation
  ) => boolean;
  message?: IValidationMessage;
}

type IFormValidations = Record<
  IFormValidationKey,
  { validations: IValidation[] }
>;

const FORM_VALIDATIONS: IFormValidations = {
  name: {
    validations: [
      {
        name: "required",
        isValid: (formData) => formData.name.trim().length > 0,
        message: "Enter a label name",
      },
    ],
  },
  labelQuery: {
    validations: [
      {
        name: "requiredForDynamic",
        isValid: (formData) => {
          if (formData.type !== "dynamic") {
            return true;
          }
          return formData.labelQuery.trim().length > 0;
        },
        message: "Enter a query",
      },
    ],
  },
  vitalValue: {
    validations: [
      {
        name: "requiredForHostVitals",
        isValid: (formData) => {
          if (formData.type !== "host_vitals") {
            return true;
          }
          return formData.vitalValue.trim().length > 0;
        },
        message: "Select a criterion",
      },
      {
        // A custom-vital criterion is incomplete without a selected definition id.
        name: "customVitalRequiresId",
        isValid: (formData) => {
          if (
            formData.type !== "host_vitals" ||
            formData.vital !== CUSTOM_HOST_VITAL_CRITERION
          ) {
            return true;
          }
          return formData.customHostVitalId != null;
        },
        message: "Select a criterion",
      },
      {
        name: "idpCustomAttributeRequiresName",
        isValid: (formData) => {
          if (
            formData.type !== "host_vitals" ||
            formData.vital !== IDP_CUSTOM_ATTRIBUTE_CRITERION
          ) {
            return true;
          }
          return !!formData.idpCustomAttribute;
        },
        message: "Select a criterion",
      },
    ],
  },
};

const getErrorMessage = (
  formData: INewLabelFormData,
  message?: IValidationMessage
) => {
  if (message === undefined || typeof message === "string") {
    return message;
  }
  return message(formData);
};

export const validateNewLabelFormData = (
  formData: INewLabelFormData
): INewLabelFormValidation => {
  const formValidation: INewLabelFormValidation = { isValid: true };

  (Object.keys(FORM_VALIDATIONS) as IFormValidationKey[]).forEach((objKey) => {
    const failedValidation = FORM_VALIDATIONS[objKey].validations.find(
      (validation) => !validation.isValid(formData, formValidation)
    );

    if (!failedValidation) {
      switch (objKey) {
        case "name":
          formValidation.name = { isValid: true };
          break;
        case "labelQuery":
          formValidation.labelQuery = { isValid: true };
          break;
        case "vitalValue":
          formValidation.criteria = { isValid: true };
          break;
        default: {
          break;
        }
      }
    } else {
      formValidation.isValid = false;
      const message = getErrorMessage(formData, failedValidation.message);
      switch (objKey) {
        case "name":
          formValidation.name = { isValid: false, message };
          break;
        case "labelQuery":
          formValidation.labelQuery = { isValid: false, message };
          break;
        case "vitalValue":
          formValidation.criteria = { isValid: false, message };
          break;
        default: {
          break;
        }
      }
    }
  });

  return formValidation;
};
