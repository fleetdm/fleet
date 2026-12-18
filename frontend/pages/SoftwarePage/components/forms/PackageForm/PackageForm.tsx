// Used in AddPackageModal.tsx and EditSoftwareModal.tsx

import classnames from "classnames";
import React, { useState, useEffect, useCallback, useContext } from "react";
import { useDebouncedCallback } from "use-debounce";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import FileUploader from "components/FileUploader";
import InfoBanner from "components/InfoBanner";
import { DropdownTargetLabelSelector } from "components/TargetLabelSelector";
import { notify } from "components/ToastNotification";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import useGitOpsMode from "hooks/useGitOpsMode";
import { ILabelSummary } from "interfaces/label";
import { isScriptOnlyPackageType } from "interfaces/package_type";
import {
  IAppStoreApp,
  ISoftwarePackage,
  SoftwareCategory,
} from "interfaces/software";
import SoftwareOptionsSelector from "pages/SoftwarePage/components/forms/SoftwareOptionsSelector";
import {
  CUSTOM_TARGET_OPTIONS,
  generateHelpText,
  generateSelectedLabels,
  getCustomTarget,
  getTargetType,
} from "pages/SoftwarePage/helpers";
import { ADD_SOFTWARE_ERROR_PREFIX } from "pages/SoftwarePage/SoftwareAddPage/helpers";
import { GitOpsCustomPackageBanner } from "pages/SoftwarePage/SoftwareAddPage/SoftwareCustomPackage/SoftwareCustomPackage";
import { EDIT_SOFTWARE_ERROR_PREFIX } from "pages/SoftwarePage/SoftwareTitleDetailsPage/EditSoftwareModal/helpers";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";
import {
  formatFileSize,
  getExtensionFromFileName,
  getFileDetails,
} from "utilities/file/fileUtils";
import getDefaultInstallScript from "utilities/software_install_scripts";
import getDefaultUninstallScript from "utilities/software_uninstall_scripts";

import PackageAdvancedOptions from "../PackageAdvancedOptions";
import SoftwareDeploySlider from "../SoftwareDeploySlider";

import {
  createTooltipContent,
  estimateUploadSize,
  generateFormValidation,
} from "./helpers";

export const baseClass = "package-form";

export interface IPackageFormData {
  software: File | null;
  preInstallQuery?: string;
  installScript: string;
  postInstallScript?: string;
  uninstallScript?: string;
  selfService: boolean;
  targetType: string;
  customTarget: string;
  labelTargets: Record<string, boolean>;
  automaticInstall: boolean; // Used on add but not edit
  categories: string[];
  isFleetMaintainedApp?: boolean;
}

export interface IPackageFormValidation {
  isValid: boolean;
  software: { isValid: boolean };
  preInstallQuery?: { isValid: boolean; message?: string };
  installScript?: { isValid: boolean; message?: string };
  uninstallScript?: { isValid: boolean; message?: string };
  customTarget?: { isValid: boolean };
}

const getGraphicName = (ext: string) => {
  if (ext === "sh") {
    return "file-sh";
  } else if (ext === "ps1") {
    return "file-ps1";
  } else if (ext === "py") {
    return "file-py";
  }
  return "file-pkg";
};

export const IPA_DUAL_PLATFORM_BANNER_COPY =
  "iOS apps are added for iOS and iPadOS, and each is edited separately. tvOS apps are added for tvOS only.";

const renderIpaDualPlatformBanner = () => (
  <InfoBanner
    icon="info"
    iconColor="ui-fleet-black-50"
    className={`${baseClass}__ipa-dual-platform-banner`}
  >
    {IPA_DUAL_PLATFORM_BANNER_COPY}
  </InfoBanner>
);

const renderSoftwareDeployWarningBanner = () => (
  <InfoBanner
    color="yellow"
    className={`${baseClass}__deploy-warning`}
    cta={
      <CustomLink
        url={`${LEARN_MORE_ABOUT_BASE_LINK}/query-templates-for-automatic-install-software`}
        text="Learn more"
        newTab
      />
    }
  >
    Installing software over existing installations might cause issues.
    Fleet&apos;s policy may not detect these existing installations. Please
    create a test fleet in Fleet to verify a smooth installation.
  </InfoBanner>
);

const renderFileTypeMessage = () => {
  return (
    <>
      <TooltipWrapper tipContent="Supports .pkg, .sh, and .py">
        macOS
      </TooltipWrapper>
      ,{" "}
      <TooltipWrapper tipContent="Supports .ipa">
        iOS/iPadOS/tvOS
      </TooltipWrapper>
      ,{" "}
      <TooltipWrapper tipContent="Supports .msi, .exe, .ps1">
        Windows
      </TooltipWrapper>
      , or{" "}
      <TooltipWrapper tipContent="Supports .deb, .rpm, .tar.gz, .sh, and .py">
        Linux
      </TooltipWrapper>
    </>
  );
};

interface IPackageFormProps {
  labels: ILabelSummary[];
  showSchemaButton?: boolean;
  onCancel: () => void;
  onSubmit: (formData: IPackageFormData) => void;
  onClickShowSchema?: () => void;
  onClickPreviewEndUserExperience: (isIosOrIpadosApp: boolean) => void;
  isEditingSoftware?: boolean;
  isFleetMaintainedApp?: boolean;
  /** Installer being edited — seeds the form's target-type / label / category
   * defaults. Only passed on the edit flow (`EditSoftwareModal`); the add flow
   * leaves it undefined. Not a `File` — the user's newly-picked file lands in
   * `formData.software` after `onFileSelect`. */
  defaultSoftware?: ISoftwarePackage | IAppStoreApp;
  defaultInstallScript?: string;
  defaultPreInstallQuery?: string;
  defaultPostInstallScript?: string;
  defaultUninstallScript?: string;
  defaultSelfService?: boolean;
  defaultCategories?: SoftwareCategory[] | null;
  className?: string;
  /** Indicates that this PackageForm deals with an entity that can be managed by GitOps, and so should be disabled when gitops mode is enabled */
  gitopsCompatible?: boolean;
  /** When provided, the categories list is fetched dynamically for this fleet. */
  teamId?: number;
  /** Set when this form is mounted inside the multi-package add modal.
   * Renders a contextual banner just under the file chooser — GitOps copy
   * when GitOps mode is on, the first-added-wins copy otherwise. Other
   * call sites (single-package add page, edit modal) leave it false. */
  multiPackageContext?: boolean;
  /** Restricts the file picker to a specific platform/file type when set —
   * used by the multi-package add modal so a second .pkg upload can't slip
   * onto a Linux title. Falls back to PackageForm's full all-platforms accept
   * + message when omitted. */
  restrictedFileAccept?: string;
  restrictedFileTypeLabel?: React.ReactNode;
  /** Overrides the initial `targetType` for new (non-editing) forms. The
   * multi-package add modal preselects `"Custom"` per Figma. */
  initialTargetType?: string;
  preInstallQueryLocked?: boolean;
}
// application/gzip is used for .tar.gz files because browsers can't handle double-extensions correctly
const ACCEPTED_EXTENSIONS =
  ".pkg,.msi,.exe,.deb,.rpm,application/gzip,.tgz,.sh,.ps1,.py,.ipa";

// Matches the FileUploader's drop-rejection fallback so picker and drop
// report the same copy when a user picks a type the installer can't handle.
const UNSUPPORTED_FILE_TYPE_ERROR = "File type isn't supported";

const PackageForm = ({
  labels,
  showSchemaButton = false,
  onClickShowSchema,
  onCancel,
  onSubmit,
  onClickPreviewEndUserExperience,
  isEditingSoftware = false,
  isFleetMaintainedApp = false,
  defaultSoftware,
  defaultInstallScript,
  defaultPreInstallQuery,
  defaultPostInstallScript,
  defaultUninstallScript,
  defaultSelfService,
  defaultCategories,
  className,
  gitopsCompatible = false,
  teamId,
  multiPackageContext = false,
  restrictedFileAccept,
  restrictedFileTypeLabel,
  initialTargetType,
  preInstallQueryLocked = false,
}: IPackageFormProps) => {
  const { gitOpsModeEnabled, repoURL } = useGitOpsMode("software");
  const { config } = useContext(AppContext);
  const maxSoftwarePackageSize = config?.max_software_package_size;

  const initialFormData: IPackageFormData = {
    // `formData.software` is typed as `File | null` (its shape once a user
    // picks a file), but on the edit flow we seed it with the existing
    // installer so truthy-gated UI (advanced options, file details) reads
    // correctly before any re-upload. `File` is not extended to include the
    // installer types because `formData.software` becomes a real `File` the
    // moment `onFileSelect` fires, and downstream (multipart upload) needs
    // that shape.
    software: ((defaultSoftware as unknown) as File) || null,
    installScript: defaultInstallScript || "",
    preInstallQuery: defaultPreInstallQuery || "",
    postInstallScript: defaultPostInstallScript || "",
    uninstallScript: defaultUninstallScript || "",
    selfService: defaultSelfService || false,
    targetType: initialTargetType ?? getTargetType(defaultSoftware),
    customTarget: getCustomTarget(defaultSoftware),
    labelTargets: generateSelectedLabels(defaultSoftware),
    automaticInstall: false,
    categories: defaultCategories || [],
    isFleetMaintainedApp,
  };

  const [formData, setFormData] = useState<IPackageFormData>(initialFormData);
  const [formValidation, setFormValidation] = useState<IPackageFormValidation>({
    isValid: false,
    software: { isValid: false },
  });
  const [uploaderError, setUploaderError] = useState<string | null>(null);
  const [showLabelsError, setShowLabelsError] = useState(false);

  const hasSelectedLabel = Object.values(formData.labelTargets).some(
    (v) => v === true
  );
  const labelsRequired = formData.targetType === "Custom" && !hasSelectedLabel;
  const labelsError =
    showLabelsError && labelsRequired ? "Select at least one label" : null;

  // GitOps mode hides the target selector, so a "Custom" target with no labels
  // can never be satisfied: the picker that would fix it isn't rendered, and
  // Save stays disabled with nothing on screen to explain why. Targeting comes
  // from YAML in that mode, so normalize to the default instead.
  //
  // This runs as an effect rather than in the initial state because `config`
  // loads asynchronously — GitOps mode often isn't known yet on first render.
  // Rows that already carry labels (the edit flow) are left alone so their
  // targeting isn't silently dropped.
  useEffect(() => {
    if (!gitOpsModeEnabled) {
      return;
    }
    const hasLabelTargets = Object.values(formData.labelTargets).some(Boolean);
    if (formData.targetType !== "Custom" || hasLabelTargets) {
      return;
    }
    const normalized = { ...formData, targetType: "All hosts" };
    setFormData(normalized);
    // Validation is held in state and only recomputed on change handlers, so
    // it has to be refreshed here too — otherwise a file chosen before config
    // resolved leaves behind a failure for the target we just normalized away,
    // and Save stays disabled.
    setFormValidation(generateFormValidation(normalized));
  }, [gitOpsModeEnabled, formData]);

  const notifyTooLarge = () => {
    const errorPrefix = isEditingSoftware
      ? EDIT_SOFTWARE_ERROR_PREFIX
      : ADD_SOFTWARE_ERROR_PREFIX;
    notify.error(
      `${errorPrefix} The maximum file size is ${formatFileSize(
        maxSoftwarePackageSize || 0
      )}.`
    );
  };

  const onFileSelect = (files: FileList | null) => {
    if (files && files.length > 0) {
      const file = files[0];

      // Reject before uploading if file size is too big
      if (
        maxSoftwarePackageSize !== undefined &&
        file.size > maxSoftwarePackageSize
      ) {
        notifyTooLarge();
        return;
      }

      // Only populate default install/uninstall scripts when adding (but not editing) software
      if (isEditingSoftware) {
        const newData = { ...formData, software: file };
        setFormData(newData);

        setFormValidation(generateFormValidation(newData));
        setUploaderError(null);
      } else {
        // The picker's `accept` filter can let unsupported types through
        // (e.g. Chrome's `application/gzip` table includes bare `.gz`), so
        // mirror the uploader's inline "File type isn't supported" rather
        // than toasting the raw script-mapping error.
        let newDefaultInstallScript: string;
        try {
          newDefaultInstallScript = getDefaultInstallScript(file.name);
        } catch {
          setUploaderError(UNSUPPORTED_FILE_TYPE_ERROR);
          return;
        }

        let newDefaultUninstallScript: string;
        try {
          newDefaultUninstallScript = getDefaultUninstallScript(file.name);
        } catch {
          setUploaderError(UNSUPPORTED_FILE_TYPE_ERROR);
          return;
        }

        const newData = {
          ...formData,
          software: file,
          installScript: newDefaultInstallScript || "",
          uninstallScript: newDefaultUninstallScript || "",
        };
        setFormData(newData);
        setFormValidation(generateFormValidation(newData));
        setUploaderError(null);
      }
    }
  };

  const onFormSubmit = (evt: React.FormEvent<HTMLFormElement>) => {
    evt.preventDefault();

    setShowLabelsError(labelsRequired);
    if (labelsRequired) return;

    // The server caps the whole request body, and not just the file.
    if (
      maxSoftwarePackageSize !== undefined &&
      estimateUploadSize(formData) > maxSoftwarePackageSize
    ) {
      notifyTooLarge();
      return;
    }

    onSubmit(formData);
  };

  const onChangeInstallScript = (value: string) => {
    const newData = { ...formData, installScript: value };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
  };

  // Also validate 3s after the user stops typing, so a stale pause surfaces
  // a syntax warning without flashing mid-token. Blur / submit still fire
  // immediately. The warning is advisory: Save isn't gated on preInstallQuery
  // validity.
  const debounceValidatePreInstallQuery = useDebouncedCallback(
    (value?: string) => {
      setFormValidation(
        generateFormValidation({ ...formData, preInstallQuery: value })
      );
    },
    3000
  );

  const onChangePreInstallQuery = (value?: string) => {
    setFormData({ ...formData, preInstallQuery: value });
    // Clear any existing syntax error immediately on change — the 3s debounce
    // will re-add it if the query is still invalid once the user stops typing.
    if (formValidation.preInstallQuery?.message) {
      setFormValidation({
        ...formValidation,
        preInstallQuery: { isValid: true, message: "" },
      });
    }
    debounceValidatePreInstallQuery(value);
  };

  const onBlurPreInstallQuery = () => {
    setFormValidation(generateFormValidation(formData));
  };

  const onChangePostInstallScript = (value?: string) => {
    const newData = { ...formData, postInstallScript: value };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
  };

  const onChangeUninstallScript = (value?: string) => {
    const newData = { ...formData, uninstallScript: value };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
  };

  const onToggleAutomaticInstall = useCallback(
    (value?: boolean) => {
      const automaticInstall =
        typeof value === "boolean" ? value : !formData.automaticInstall;

      setFormData({ ...formData, automaticInstall });
    },
    [formData]
  );

  const onToggleSelfService = () => {
    const newData = { ...formData, selfService: !formData.selfService };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
  };

  const onSelectCategory = ({
    name,
    value,
  }: {
    name: string;
    value: boolean;
  }) => {
    let newCategories: string[];

    if (value) {
      // Add the name if not already present
      newCategories = formData.categories.includes(name)
        ? formData.categories
        : [...formData.categories, name];
    } else {
      // Remove the name if present
      newCategories = formData.categories.filter((cat) => cat !== name);
    }

    const newData = {
      ...formData,
      categories: newCategories,
    };

    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
  };

  const onSelectTargetType = (value: string) => {
    const newData = { ...formData, targetType: value };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
    if (value === "All hosts") setShowLabelsError(false);
  };

  const onSelectCustomTarget = (value: string) => {
    const newData = { ...formData, customTarget: value };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
  };

  const onSelectLabel = ({ name, value }: { name: string; value: boolean }) => {
    const newData = {
      ...formData,
      labelTargets: { ...formData.labelTargets, [name]: value },
    };
    setFormData(newData);
    setFormValidation(generateFormValidation(newData));
    if (value) setShowLabelsError(false);
  };

  const disableFieldsForGitOps = gitopsCompatible && gitOpsModeEnabled;
  const isSubmitDisabled = !formValidation.isValid || disableFieldsForGitOps;
  const submitTooltipContent = createTooltipContent(
    formValidation,
    repoURL,
    disableFieldsForGitOps
  );

  const classNames = classnames(baseClass, className);

  const ext = getExtensionFromFileName(formData?.software?.name || "");
  const isExePackage = ext === "exe";
  const isTarballPackage = ext === "tar.gz";
  const isScriptPackage = isScriptOnlyPackageType(ext);
  const isIpaPackage = ext === "ipa";
  // The platform of an .ipa is only known once Fleet has read the archive.
  const isTvosPackage =
    isEditingSoftware &&
    (defaultSoftware as ISoftwarePackage | undefined)?.platform === "tvos";
  // We currently don't support replacing a tarball package, and FMAs use the
  // page-level Versions modal to switch versions rather than a file replace.
  const canEditFile =
    isEditingSoftware && !isTarballPackage && !isFleetMaintainedApp;

  // If a user preselects automatic install and then uploads a:
  // exe, tarball, script, or ipa which automatic install is not supported,
  // the form will default back to manual install
  useEffect(() => {
    if (
      (isExePackage || isTarballPackage || isScriptPackage || isIpaPackage) &&
      formData.automaticInstall
    ) {
      onToggleAutomaticInstall(false);
    }
  }, [
    formData.automaticInstall,
    isExePackage,
    isTarballPackage,
    isScriptPackage,
    isIpaPackage,
    onToggleAutomaticInstall,
  ]);

  // Show advanced options for any selected package except .ipa (includes script packages).
  const showAdvancedOptions = formData.software && !isIpaPackage;

  const showDeploySoftwareSlider =
    !!formData.software && // show after selection
    !gitOpsModeEnabled && // hide in gitOps mode
    !isEditingSoftware && // show only on add, not edit
    !multiPackageContext && // hide in the multi-package add modal — per Figma 2:130 the modal omits the deploy slider
    // automatic install is not supported for ipa packages, exe, tarball, or script packages
    !isIpaPackage &&
    !isExePackage &&
    !isTarballPackage &&
    !isScriptPackage;

  // 4.83+ Show deploy slider on add if the package type supports it.
  // Hide from gitOps mode
  const renderSoftwareDeploySlider = () => (
    <>
      <SoftwareDeploySlider
        deploySoftware={formData.automaticInstall}
        onToggleDeploySoftware={onToggleAutomaticInstall}
      />
      {formData.automaticInstall && renderSoftwareDeployWarningBanner()}
    </>
  );

  // GitOps mode hides SoftwareOptionsSelector and TargetLabelSelector.
  // The options selector exposes Self-service on Add and Edit; categories
  // remain edit-only inside SoftwareOptionsSelector. The target selector
  // shows whenever a package is being staged — on Edit, in the
  // multi-package Add modal, and on the single-package Add page once a file
  // is chosen — because every package on a title needs its own label scope.
  // Apple TVs have no self-service, and the options are self-service only.
  const showSoftwareOptionsSelector =
    !gitOpsModeEnabled &&
    !isTvosPackage &&
    (isEditingSoftware || !!formData.software);
  const showTargetLabelSelector =
    !gitOpsModeEnabled &&
    (isEditingSoftware || multiPackageContext || !!formData.software);

  const renderSoftwareOptionsSelector = () => (
    <SoftwareOptionsSelector
      formData={formData}
      onToggleSelfService={onToggleSelfService}
      onSelectCategory={onSelectCategory}
      isEditingSoftware={isEditingSoftware}
      onClickPreviewEndUserExperience={() =>
        onClickPreviewEndUserExperience(isIpaPackage)
      }
      teamId={teamId}
    />
  );

  const renderTargetLabelSelector = () => (
    <>
      {/* Fleet-maintained apps and .ipa titles can't have multiple versions. */}
      {(isEditingSoftware || multiPackageContext) &&
        !isIpaPackage &&
        !isFleetMaintainedApp && (
          <InfoBanner
            icon="info"
            iconColor="ui-fleet-black-50"
            className={`${baseClass}__multi-package-banner`}
          >
            If multiple versions target the same host, Fleet will deploy the one
            that was added first.
            <br />
            Want to roll out a new version to multiple hosts?{" "}
            <CustomLink
              url={`${LEARN_MORE_ABOUT_BASE_LINK}/roll-out-new-package-version`}
              text="Learn how"
              newTab
            />
          </InfoBanner>
        )}
      <DropdownTargetLabelSelector
        selectedTargetType={formData.targetType}
        selectedCustomTarget={formData.customTarget}
        selectedLabels={formData.labelTargets}
        customTargetOptions={CUSTOM_TARGET_OPTIONS}
        className={`${baseClass}__target`}
        onSelectTargetType={onSelectTargetType}
        onSelectCustomTarget={onSelectCustomTarget}
        onSelectLabel={onSelectLabel}
        labels={labels || []}
        dropdownHelpText={
          formData.targetType === "Custom" &&
          generateHelpText(formData.automaticInstall, formData.customTarget)
        }
        labelsError={labelsError}
      />
    </>
  );

  return (
    <div className={classNames}>
      <form className={`${baseClass}__form`} onSubmit={onFormSubmit}>
        <FileUploader
          canEdit={canEditFile}
          graphicName={getGraphicName(ext || "")}
          accept={restrictedFileAccept ?? ACCEPTED_EXTENSIONS}
          message={restrictedFileTypeLabel ?? renderFileTypeMessage()}
          onFileUpload={onFileSelect}
          buttonMessage="Choose file"
          buttonType="secondary"
          className={`${baseClass}__file-uploader`}
          fileDetails={
            formData.software ? getFileDetails(formData.software) : undefined
          }
          internalError={uploaderError ?? undefined}
          gitopsCompatible={gitopsCompatible}
          gitOpsModeEnabled={gitOpsModeEnabled}
        />
        {/* GitOps-mode banner lives under the file uploader because the
            target section is hidden in GitOps mode. The non-GitOps
            first-added-wins banner moved into `renderTargetLabelSelector`
            per Figma 5944-4477. */}
        {multiPackageContext && gitOpsModeEnabled && (
          <GitOpsCustomPackageBanner />
        )}
        {/* An iOS .ipa upload creates separate iOS and iPadOS titles that must
            be edited independently. Warn on Add; hide in GitOps mode
            (read-only) and on Edit (the user is already inside a
            single-platform title). */}
        {isIpaPackage &&
          !isEditingSoftware &&
          !gitOpsModeEnabled &&
          renderIpaDualPlatformBanner()}
        {(showDeploySoftwareSlider ||
          showSoftwareOptionsSelector ||
          showTargetLabelSelector) && ( // Only show container if any one component will render — avoids stray gap spacing
          <div
            // including `form` class here keeps the children fields subject to the global form
            // children styles
            className={
              gitopsCompatible && gitOpsModeEnabled
                ? `${baseClass}__form-fields--gitops-disabled form`
                : "form"
            }
          >
            {showDeploySoftwareSlider && renderSoftwareDeploySlider()}
            {(showSoftwareOptionsSelector || showTargetLabelSelector) && (
              <div className={`${baseClass}__form-frame`}>
                {showSoftwareOptionsSelector && renderSoftwareOptionsSelector()}
                {showTargetLabelSelector && renderTargetLabelSelector()}
              </div>
            )}
          </div>
        )}
        {showAdvancedOptions && (
          <PackageAdvancedOptions
            showSchemaButton={showSchemaButton}
            selectedPackage={formData.software}
            errors={{
              preInstallQuery: formValidation.preInstallQuery?.message,
            }}
            preInstallQuery={formData.preInstallQuery}
            installScript={formData.installScript}
            postInstallScript={formData.postInstallScript}
            uninstallScript={formData.uninstallScript}
            onClickShowSchema={onClickShowSchema}
            onChangePreInstallQuery={onChangePreInstallQuery}
            onBlurPreInstallQuery={onBlurPreInstallQuery}
            onChangeInstallScript={onChangeInstallScript}
            onChangePostInstallScript={onChangePostInstallScript}
            onChangeUninstallScript={onChangeUninstallScript}
            gitopsCompatible={gitopsCompatible}
            gitOpsModeEnabled={gitOpsModeEnabled}
            preInstallQueryLocked={preInstallQueryLocked}
            isFleetMaintainedApp={isFleetMaintainedApp}
          />
        )}
        <div className={`${baseClass}__action-buttons`}>
          {(() => {
            // Single source of truth for the submit button — both the
            // tooltipped and non-tooltipped branches need identical text,
            // disabled state, and type. A previous duplication let the
            // "Save" / "Add software" copy drift between branches.
            let submitText = "Add software";
            if (multiPackageContext) submitText = "Add";
            else if (isEditingSoftware) submitText = "Save";
            const submitButton = (
              <Button type="submit" disabled={isSubmitDisabled}>
                {submitText}
              </Button>
            );
            return submitTooltipContent ? (
              <TooltipWrapper
                tipContent={submitTooltipContent}
                underline={false}
                showArrow
                tipOffset={10}
                position="left"
              >
                {submitButton}
              </TooltipWrapper>
            ) : (
              submitButton
            );
          })()}

          <Button variant="secondary" onClick={onCancel}>
            Cancel
          </Button>
        </div>
      </form>
    </div>
  );
};

// Allows form not to re-render as long as its props don't change
export default React.memo(PackageForm);
