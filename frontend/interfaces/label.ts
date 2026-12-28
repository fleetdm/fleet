import PropTypes from "prop-types";

export default PropTypes.shape({
  created_at: PropTypes.string,
  updated_at: PropTypes.string,
  id: PropTypes.oneOfType([PropTypes.number]),
  name: PropTypes.string,
  query: PropTypes.string,
  label_type: PropTypes.oneOf(["regular", "builtin"]),
  label_membership_type: PropTypes.oneOf(["dynamic", "manual"]),
  hosts_count: PropTypes.number,
  display_text: PropTypes.string,
  count: PropTypes.number, // seems to be a repeat of hosts_count issue #1618
  host_ids: PropTypes.arrayOf(PropTypes.number),
});

export type LabelType = "regular" | "builtin";

// Valid platform values for a dynamic label, mirroring the server's
// ValidLabelPlatformVariants (server/fleet/labels.go). "" targets all
// platforms.
export const LABEL_PLATFORMS = ["", "darwin", "windows", "linux"] as const;
export type LabelPlatform = typeof LABEL_PLATFORMS[number];
export type LabelMembershipType = "dynamic" | "manual" | "host_vitals";
export const LabelMembershipTypeToDisplayCopy: Record<
  LabelMembershipType,
  string
> = {
  dynamic: "Dynamic",
  manual: "Manual",
  host_vitals: "Host vitals",
};

export type LabelHostVitalsIdpCriterion =
  | "end_user_idp_group"
  | "end_user_idp_department";

// A custom host vital is selected as a label criterion by referencing its
// definition id. The IdP enum values self-identify their vital; the custom path
// is a single sentinel, so the id (below) is what distinguishes one custom vital
// from another.
export const CUSTOM_HOST_VITAL_CRITERION = "custom_host_vital" as const;
export type LabelHostVitalsCustomCriterion = typeof CUSTOM_HOST_VITAL_CRITERION;

// A custom IdP attribute is selected by its name, as the IdP sends it. Like
// the custom host vital path, the `vital` is a single sentinel.
export const IDP_CUSTOM_ATTRIBUTE_CRITERION = "end_user_idp_custom_attribute" as const;
export type LabelHostVitalsIdpCustomAttributeCriterion = typeof IDP_CUSTOM_ATTRIBUTE_CRITERION;

export type LabelHostVitalsCriterion =
  | LabelHostVitalsIdpCriterion
  | LabelHostVitalsIdpCustomAttributeCriterion
  | LabelHostVitalsCustomCriterion;

// An IdP-based leaf: the vital enum self-identifies which vital, so no id.
type LabelIdpLeafCriterion = {
  vital: LabelHostVitalsIdpCriterion;
  value: string; // from user input
  custom_host_vital_id?: never;
  idp_custom_attribute?: never;
};

type LabelIdpCustomAttributeLeafCriterion = {
  vital: LabelHostVitalsIdpCustomAttributeCriterion;
  value: string; // from user input
  idp_custom_attribute: string;
  custom_host_vital_id?: never;
};

// A custom-host-vital leaf: the sentinel `vital` alone doesn't identify which
// vital, so `custom_host_vital_id` is required.
type LabelCustomLeafCriterion = {
  vital: LabelHostVitalsCustomCriterion;
  value: string; // from user input
  custom_host_vital_id: number;
  idp_custom_attribute?: never;
};

export type LabelLeafCriterion =
  | LabelIdpLeafCriterion
  | LabelIdpCustomAttributeLeafCriterion
  | LabelCustomLeafCriterion;

type LabelAndCriterion = {
  and: LabelHostVitalsCriteria[];
};

type LabelOrCriterion = {
  or: LabelHostVitalsCriteria[];
};

export type LabelHostVitalsCriteria =
  | LabelLeafCriterion
  | LabelAndCriterion
  | LabelOrCriterion;

export interface ILabelSummary {
  id: number;
  name: string;
  description?: string;
  label_type: LabelType;
}

/** Osquery platform mapped to its built-in label's name. */
export const PLATFORM_NAME_TO_LABEL_NAME = {
  darwin: "macOS",
  windows: "MS Windows",
  linux: "All Linux",
  chrome: "chrome",
  ios: "iOS",
  ipados: "iPadOS",
  tvos: "tvOS",
  android: "Android",
} as const;

/**
 * Finds the built-in label for a platform in a labels summary, for linking to
 * the hosts page filtered to that platform. A user-created label with the same
 * name never matches.
 */
export const getBuiltinPlatformLabelId = (
  labels: ILabelSummary[] | undefined,
  platform: keyof typeof PLATFORM_NAME_TO_LABEL_NAME
): number | undefined =>
  labels?.find(
    (label) =>
      label.label_type === "builtin" &&
      label.name === PLATFORM_NAME_TO_LABEL_NAME[platform]
  )?.id;

export interface ILabelSoftwareTitle {
  id: number;
  name: string;
}

export interface ILabelQuery {
  id: number;
  name: string;
}

export interface ILabelPolicy {
  id: number;
  name: string;
}

export interface ILabel extends ILabelSummary {
  created_at: string;
  updated_at: string;
  uuid?: string;
  host_count?: number; // returned for built-in labels but not custom labels
  display_text: string;
  count: number; // seems to be a repeat of hosts_count issue #1618
  type?: "custom" | "platform" | "status" | "all";
  slug?: string; // e.g., "labels/13" | "online"
  target_type?: string; // e.g., "labels"
  author_id?: number;
  fleet_id: number | null;
  fleet_name?: string | null; // returned on individual label endpoints but not list endpoints

  label_membership_type: LabelMembershipType;

  // dynamic-specific
  query: string; // does return '""' for other types
  platform: LabelPlatform; // "" for non-dynamic label types, and for dynamic labels targeting all platforms

  // host_vitals-specific
  criteria: LabelHostVitalsCriteria | null;

  // manual-specific
  host_ids: number[] | null;
}

// corresponding to fleet>server>fleet>labels.go>LabelSpec
export interface ILabelSpecResponse {
  specs: {
    id: number;
    name: string;
    description: string;
    query: string;
    platform?: LabelPlatform;
    label_type?: LabelType;
    label_membership_type: LabelMembershipType;
    hosts?: string[];
  };
}
