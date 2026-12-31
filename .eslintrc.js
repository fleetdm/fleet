const path = require("path");

module.exports = {
  extends: [
    "airbnb",
    "plugin:jest/recommended",
    "plugin:react-hooks/recommended",
    "plugin:@typescript-eslint/recommended",
    "plugin:prettier/recommended",
    "plugin:storybook/recommended",
  ],
  parser: "@typescript-eslint/parser",
  plugins: ["jest", "react", "@typescript-eslint"],
  env: {
    node: true,
    mocha: true,
    browser: true,
    "jest/globals": true,
  },
  globals: {
    expect: false,
    describe: false,
  },
  rules: {
    camelcase: "off",
    "consistent-return": 1,
    "arrow-body-style": 0,
    "max-len": 0,
    "no-unused-expressions": 0,
    "no-console": 0,
    "space-before-function-paren": 0,
    "react/prefer-stateless-function": 0,
    "react/no-multi-comp": 0,
    "react/no-unused-prop-types": [
      1,
      {
        customValidators: [],
        skipShapeProps: true,
      },
    ],
    "react/require-default-props": 0,
    // TODO set default props and enable this check
    "react/jsx-filename-extension": [
      1,
      {
        extensions: [".jsx", ".tsx"],
      },
    ],
    "react-hooks/exhaustive-deps": 1,
    "no-param-reassign": 0,
    "new-cap": 0,
    "import/no-unresolved": [
      2,
      {
        caseSensitive: false,
      },
    ],
    "linebreak-style": 0,
    "import/no-named-as-default": "off",
    "import/no-named-as-default-member": "off",
    "import/extensions": 0,
    "import/no-extraneous-dependencies": 0,
    "no-underscore-dangle": 0,
    "jsx-a11y/no-static-element-interactions": "off",
    // note you must disable the base rule as it can report incorrect errors. more info here:
    // https://github.com/typescript-eslint/typescript-eslint/blob/master/packages/eslint-plugin/docs/rules/no-use-before-define.md
    "no-use-before-define": "off",
    "@typescript-eslint/no-use-before-define": ["error"],
    // turn off and override to not run this on js and jsx files. More info here:
    // https://github.com/typescript-eslint/typescript-eslint/blob/master/packages/eslint-plugin/docs/rules/explicit-module-boundary-types.md#configuring-in-a-mixed-jsts-codebase
    "@typescript-eslint/explicit-module-boundary-types": "off",
    // Most of the js modules written by us need to be rewritten into TS. Until then
    // we use ts-ignore comment to ignore the error TS gives us from not having those modules
    // declared (TS7016). This is done on purpose as there is not time to rewrite everything in TS.
    "@typescript-eslint/ban-ts-comment": "off",
    "no-shadow": "off",
    // replaced by ts-eslint rule below
    "@typescript-eslint/no-shadow": "error",
    // There is a bug with these rules in our version of jsx-a11y plugin (5.1.1)
    // To upgrade our version of the plugin we would need to make more changes
    // with eslint-config-airbnb, so we will just turn off for now.
    "jsx-a11y/heading-has-content": "off",
    "jsx-a11y/anchor-has-content": "off",
    // Blocks new uses of the old `TableContainer` wrapper. Migrate the page
    // to the new `components/Table` instead. Files that still import the old
    // component are listed in the override below; delete your file's entry
    // when its migration PR lands. When the list reaches zero, the rule can
    // come out entirely and `components/TableContainer` can be deleted.
    //
    // Scope: exact `components/TableContainer` name only. Subpath imports
    // (shared cells like `TextCell`, `TooltipTruncatedTextCell`, and utils
    // like `TableCount`, `TableLayoutContext`) are NOT blocked because the
    // new Table re-exports them from `components/Table`; callers should
    // migrate to the new barrel at their own pace. The final cleanup PR
    // will need to lift any remaining shared cells out of the legacy tree
    // before the folder can be deleted.
    "no-restricted-imports": [
      "error",
      {
        paths: [
          {
            name: "components/TableContainer",
            message:
              "Use the new Table component from `components/Table` instead.",
          },
        ],
      },
    ],
  },
  overrides: [
    {
      // Legacy TableContainer consumers not yet migrated to `components/Table`.
      // When a file in this list migrates, delete its entry.
      files: [
        "frontend/components/TargetsInput/TargetsInput.tsx",
        "frontend/pages/admin/IntegrationsPage/cards/AssetManagement/AssetManagement.tsx",
        "frontend/pages/admin/IntegrationsPage/cards/Integrations/TicketDestinations.tsx",
        "frontend/pages/admin/IntegrationsPage/cards/MdmSettings/AppleBusinessManagerPage/components/AppleBusinessManagerTable/AppleBusinessManagerTable.tsx",
        "frontend/pages/admin/IntegrationsPage/cards/MdmSettings/VppPage/components/VppTable/VppTable.tsx",
        "frontend/pages/admin/ManageFleetsPage/TeamDetailsWrapper/UsersPage/UsersPage.tsx",
        "frontend/pages/admin/ManageUsersPage/components/ApiEndpointSelectorTable/ApiEndpointSelectorTable.tsx",
        "frontend/pages/admin/ManageUsersPage/components/UsersTable/UsersTable.tsx",
        "frontend/pages/DashboardPage/cards/MDM/MDM.tsx",
        "frontend/pages/DashboardPage/cards/Software/Software.tsx",
        "frontend/pages/DashboardPage/components/MdmSolutionModal/MdmSolutionModal.tsx",
        "frontend/pages/hosts/details/cards/AISessions/AISessions.tsx",
        "frontend/pages/hosts/details/cards/Certificates/CertificatesTable/CertificatesTable.tsx",
        "frontend/pages/hosts/details/cards/Controls/Controls.tsx",
        "frontend/pages/hosts/details/cards/HostSoftwareLibrary/HostSoftwareLibraryTable/HostSoftwareLibraryTable.tsx",
        "frontend/pages/hosts/details/cards/LocalUserAccounts/LocalUserAccounts.tsx",
        "frontend/pages/hosts/details/cards/MunkiIssues/MunkiIssues.tsx",
        "frontend/pages/hosts/details/cards/Policies/HostPolicies.tsx",
        "frontend/pages/hosts/details/cards/Queries/HostQueries.tsx",
        "frontend/pages/hosts/details/cards/Software/HostSoftwareTable/HostSoftwareTable.tsx",
        "frontend/pages/hosts/details/cards/Software/SelfService/components/SelfServiceTable/SelfServiceTable.tsx",
        "frontend/pages/hosts/details/DeviceUserPage/components/SettingUpYourDevice/SetupStatusTable/SetupStatusTable.tsx",
        "frontend/pages/hosts/details/HostQueryReport/HQRTable/HQRTable.tsx",
        "frontend/pages/hosts/ManageHostsPage/ManageHostsPage.tsx",
        "frontend/pages/labels/ManageLabelsPage/LabelsTable/LabelsTable.tsx",
        "frontend/pages/ManageControlsPage/OSSettings/cards/ConfigurationProfiles/components/ConfigProfileStatusTable/ConfigProfileStatusTable.tsx",
        "frontend/pages/ManageControlsPage/OSSettings/cards/DiskEncryption/components/DiskEncryptionTable/DiskEncryptionTable.tsx",
        "frontend/pages/ManageControlsPage/OSUpdates/components/OSVersionTable/OSVersionTable.tsx",
        "frontend/pages/ManageControlsPage/Scripts/ScriptBatchDetailsPage/components/ScriptBatchHostsTable/ScriptBatchHostsTable.tsx",
        "frontend/pages/ManageControlsPage/SetupExperience/cards/BootstrapPackage/components/BootstrapPackageTable/BootstrapPackageTable.tsx",
        "frontend/pages/ManageControlsPage/SetupExperience/cards/InstallSoftware/components/InstallSoftwareTable/InstallSoftwareTable.tsx",
        "frontend/pages/ManageControlsPage/Variables/cards/GlobalVariables/GlobalVariables.tsx",
        "frontend/pages/policies/details/components/PolicyAutomationsActivitiesTable/PolicyAutomationsActivitiesTable.tsx",
        "frontend/pages/policies/edit/components/PolicyErrorsTable/PolicyErrorsTable.tsx",
        "frontend/pages/policies/edit/components/PolicyResultsTable/PolicyResultsTable.tsx",
        "frontend/pages/queries/details/components/QueryReport/QueryReport.tsx",
        "frontend/pages/queries/edit/components/QueryResults/QueryResults.tsx",
        "frontend/pages/queries/ManageQueriesPage/components/QueriesTable/QueriesTable.tsx",
        "frontend/pages/SoftwarePage/components/modals/CategoriesEndUserExperienceModal/CategoriesEndUserExperienceModal.tsx",
        "frontend/pages/SoftwarePage/components/tables/OSKernelsTable/OSKernelsTable.tsx",
        "frontend/pages/SoftwarePage/components/tables/SoftwareVulnerabilitiesTable/SoftwareVulnerabilitiesTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareAddPage/SoftwareFleetMaintained/FleetMaintainedAppsTable/FleetMaintainedAppsTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareInventory/SoftwareInventoryTable/SoftwareInventoryTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareLibrary/SoftwareLibraryTable/SoftwareLibraryTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareOS/SoftwareOSTable/SoftwareOSTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareTitleDetailsPage/SoftwareInstallerCard/InstallerPoliciesTable/InstallerPoliciesTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareTitleDetailsPage/TitleVersionsTable/TitleVersionsTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareVulnerabilities/SoftwareVulnerabilitiesTable/SoftwareVulnerabilitiesTable.tsx",
        "frontend/pages/SoftwarePage/SoftwareVulnerabilityDetailsPage/SoftwareVulnOSVersions/SoftwareVulnOSVersions.tsx",
        "frontend/pages/SoftwarePage/SoftwareVulnerabilityDetailsPage/SoftwareVulnSoftwareVersions/SoftwareVulnSoftwareVersions.tsx",
      ],
      rules: {
        "no-restricted-imports": "off",
      },
    },
  ],
  settings: {
    "import/resolver": {
      webpack: {
        config: path.join(__dirname, "webpack.config.js"),
      },
    },
  },
};
