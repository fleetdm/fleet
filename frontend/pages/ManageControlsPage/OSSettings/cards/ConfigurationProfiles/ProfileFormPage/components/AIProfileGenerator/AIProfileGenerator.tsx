import React, {
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { InjectedRouter } from "react-router";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import DropdownWrapper from "components/forms/fields/DropdownWrapper";
import FormField from "components/forms/FormField";
import InfoBanner from "components/InfoBanner";
import Spinner from "components/Spinner";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import { IMdmConfig } from "interfaces/config";
import PATHS from "router/paths";
import { AutofillConfigProfilePlatform } from "services/entities/autofill";
import { getAIProviderErrorMessage } from "utilities/ai_provider_errors";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";
import { pluralize } from "utilities/strings/stringUtils";
import { getPathWithQueryParams, QueryParams } from "utilities/url";

import { getDiskEncryptionSettingsMessage } from "../../../components/ProfileUploader/helpers";
import ArrowLink from "../ArrowLink";
import EditTargetsModal, { IProfileTargets } from "../EditTargetsModal";
import GeneratedProfileSummary from "../GeneratedProfileSummary";
import ProfileBottomBar from "../ProfileBottomBar";
import ProfileForm from "../ProfileForm";

import useProfileGeneration, {
  GENERATION_STEP_LABELS,
  IGenerationError,
} from "./useProfileGeneration";

const baseClass = "ai-profile-generator";

// The API's limit, counted in characters as it counts them.
export const MAX_INSTRUCTIONS_LENGTH = 2000;

const OS_SETTINGS_LEARN_MORE_URL = "https://fleetdm.com/os-settings";
const LIMIT_LEARN_MORE_URL = `${LEARN_MORE_ABOUT_BASE_LINK}/build-configuration-profiles-with-ai`;

// The arrow overlaps the default offset, leaving no gap above the button.
const ACTION_TIP_OFFSET = 10;

const DEFAULT_TARGETS: IProfileTargets = {
  targetType: "All hosts",
  includeMode: "any",
  includeLabels: {},
  excludeLabels: {},
};

const PLATFORM_OPTIONS: {
  label: string;
  value: AutofillConfigProfilePlatform;
}[] = [
  { label: "Apple (macOS, iOS, iPadOS, tvOS)", value: "apple" },
  { label: "Windows", value: "windows" },
];

const isPlatformMDMOn = (
  platform: AutofillConfigProfilePlatform,
  mdm?: IMdmConfig
) =>
  platform === "apple"
    ? !!mdm?.enabled_and_configured
    : !!mdm?.windows_mdm_enabled;

/** The platforms the AI can generate for with their MDM turned on. */
export const getAIPlatformOptions = (mdm?: IMdmConfig) =>
  PLATFORM_OPTIONS.filter(({ value }) => isPlatformMDMOn(value, mdm));

const countCharacters = (text: string) => Array.from(text).length;

const getSendTooltip = (instructions: string, isLimited: boolean) => {
  if (isLimited) {
    return "You have reached the prompt limit.";
  }
  if (!instructions.trim()) {
    return "Write instructions to generate a profile";
  }
  if (countCharacters(instructions) > MAX_INSTRUCTIONS_LENGTH) {
    return `You have exceeded the ${MAX_INSTRUCTIONS_LENGTH} character limit.`;
  }
  return null;
};

interface ILimitMessageProps {
  limit?: number;
  retryAfterDays?: number;
}

const LimitMessage = ({ limit, retryAfterDays }: ILimitMessageProps) => (
  <>
    You have reached the monthly {limit ? `${limit} ` : ""}prompt limit.{" "}
    {retryAfterDays ? (
      <>
        Try again in{" "}
        <b>
          {retryAfterDays} {pluralize(retryAfterDays, "day")}
        </b>
        , or use your own AI.{" "}
      </>
    ) : (
      "Try again next month, or use your own AI. "
    )}
    <CustomLink url={LIMIT_LEARN_MORE_URL} text="Learn how" newTab />
  </>
);

// InfoBanner takes no role, so a wrapper carries it.
const ErrorBanner = ({ error }: { error: IGenerationError }) => (
  <div role="alert">
    <InfoBanner color="red" icon="error" iconColor="ui-error">
      {error.kind === "limit" && (
        <LimitMessage
          limit={error.limit}
          retryAfterDays={error.retryAfterDays}
        />
      )}
      {error.kind === "decline" && (
        <>
          Your request could not be processed. {error.reason}{" "}
          <CustomLink
            url={OS_SETTINGS_LEARN_MORE_URL}
            text="Learn more about OS settings"
            newTab
          />
        </>
      )}
      {error.kind === "provider" && (
        <>
          Couldn&apos;t generate profile.{" "}
          {getAIProviderErrorMessage(error.reason)}
        </>
      )}
      {error.kind === "failure" && (
        <>
          Couldn&apos;t generate configuration profile.
          {error.reason ? ` ${error.reason.replace(/\.$/, "")}.` : ""} Please
          try again, or create your profile manually.
        </>
      )}
    </InfoBanner>
  </div>
);

const DeliveryNotesBanner = ({ notes }: { notes: string }) => (
  <div role="note" className={`${baseClass}__delivery-notes`}>
    <InfoBanner color="yellow" icon="warning">
      {notes}
    </InfoBanner>
  </div>
);

interface IPromptBoxProps {
  value: string;
  onChange?: (value: string) => void;
  readOnly?: boolean;
  action: React.ReactNode;
}

const PromptBox = ({ value, onChange, readOnly, action }: IPromptBoxProps) => {
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const actionRef = useRef<HTMLDivElement>(null);
  // The button sits inside the text's box, so the text keeps room for it and
  // it moves left of a scroll bar that shows up; neither is known to CSS.
  const [widths, setWidths] = useState({ scrollbar: 0, action: 0 });
  const measure = useCallback(() => {
    const input = inputRef.current;
    if (!input) {
      return;
    }
    const scrollbar = input.offsetWidth - input.clientWidth;
    const actionWidth = actionRef.current?.offsetWidth ?? 0;
    setWidths((prev) =>
      prev.scrollbar === scrollbar && prev.action === actionWidth
        ? prev
        : { scrollbar, action: actionWidth }
    );
  }, []);
  useLayoutEffect(measure, [value, measure]);
  useEffect(() => {
    if (typeof ResizeObserver === "undefined" || !inputRef.current) {
      return undefined;
    }
    const observer = new ResizeObserver(measure);
    observer.observe(inputRef.current);
    return () => observer.disconnect();
  }, [measure]);

  return (
    <div
      className={`${baseClass}__prompt`}
      style={
        {
          "--prompt-scrollbar-width": `${widths.scrollbar}px`,
          "--prompt-action-width": `${widths.action}px`,
        } as React.CSSProperties
      }
    >
      <textarea
        ref={inputRef}
        aria-label="Instructions"
        className={`${baseClass}__prompt-input`}
        placeholder="Eg., disable the camera"
        value={value}
        readOnly={readOnly}
        onChange={(e) => onChange?.(e.target.value)}
        rows={3}
      />
      <div ref={actionRef} className={`${baseClass}__prompt-action`}>
        {action}
      </div>
    </div>
  );
};

interface IAIProfileGeneratorProps {
  router: InjectedRouter;
  teamId: number;
  teamName?: string;
  isPremiumTier: boolean;
  gitOpsModeEnabled: boolean;
  listPath: string;
  /** Where Create manually and the timeout go. */
  manualLocation: { pathname: string; query: QueryParams };
  /** Preselects this platform in the dropdown when its MDM is on. */
  defaultPlatform?: string;
}

/** The default Add profile view: the admin describes a profile and reviews
 * what the AI generates before adding it. */
const AIProfileGenerator = ({
  router,
  teamId,
  teamName,
  isPremiumTier,
  gitOpsModeEnabled,
  listPath,
  manualLocation,
  defaultPlatform,
}: IAIProfileGeneratorProps) => {
  const { config } = useContext(AppContext);
  const platformOptions = getAIPlatformOptions(config?.mdm);
  const [platform, setPlatform] = useState(
    (
      platformOptions.find(({ value }) => value === defaultPlatform) ??
      platformOptions[0]
    )?.value
  );
  const [instructions, setInstructions] = useState("");
  // Edits to the title and summary made before the profile arrives.
  const [edits, setEdits] = useState<{ name?: string; description?: string }>(
    {}
  );
  // Editable while generating, and kept across retries.
  const [targets, setTargets] = useState<IProfileTargets>(DEFAULT_TARGETS);
  const [showEditTargetsModal, setShowEditTargetsModal] = useState(false);

  const generation = useProfileGeneration({
    onTimeout: () =>
      router.push({ ...manualLocation, state: { aiTimedOut: true } }),
  });
  const { status, nameDescription, profile, error, step, runId } = generation;

  // Holds until the page unmounts: a run can't start after it to clear it.
  const isLimited = error?.kind === "limit";
  const sendTooltip = getSendTooltip(instructions, isLimited);
  const canSend = !sendTooltip && !!platform;

  const onGenerate = () => {
    if (!canSend || !platform) {
      return;
    }
    setEdits({});
    generation.generate({
      instructions: instructions.trim(),
      platform,
      // as the upload does: left out for Unassigned and on Free
      fleetId: isPremiumTier && teamId > 0 ? teamId : undefined,
    });
  };

  const renderCreateManually = () => (
    <ArrowLink
      router={router}
      path={getPathWithQueryParams(
        manualLocation.pathname,
        manualLocation.query
      )}
      className={`${baseClass}__create-manually`}
    >
      Create manually
    </ArrowLink>
  );

  const renderSendButton = (label: string, onClick: () => void) => (
    <TooltipWrapper
      tipContent={sendTooltip ?? label}
      position="top"
      showArrow
      tipOffset={ACTION_TIP_OFFSET}
      tooltipClass={`${baseClass}__action-tip`}
      underline={false}
    >
      <Button
        icon="arrow"
        ariaLabel={label}
        className={`${baseClass}__send ${baseClass}__action-button`}
        disabled={!canSend}
        onClick={onClick}
      />
    </TooltipWrapper>
  );

  const renderRetryButton = (isSubmitting: boolean) => (
    <TooltipWrapper
      tipContent={sendTooltip ?? "Retry"}
      position="top"
      showArrow
      tipOffset={ACTION_TIP_OFFSET}
      tooltipClass={`${baseClass}__action-tip`}
      underline={false}
    >
      <Button
        variant="secondary"
        icon="retry"
        ariaLabel="Retry"
        className={`${baseClass}__action-button`}
        // a save in flight would redirect away from the new generation
        disabled={!canSend || isSubmitting}
        onClick={onGenerate}
      />
    </TooltipWrapper>
  );

  const renderView = () => {
    // The profile and its review form.
    if (status === "done" && profile) {
      const nameFromAI = profile.name ?? nameDescription?.name ?? "";
      const deliveryNotes = profile.delivery_notes.trim();
      return (
        <ProfileForm
          // a retry starts the review over, closing and resetting its options
          key={runId}
          router={router}
          teamId={teamId}
          teamName={teamName}
          isPremiumTier={isPremiumTier}
          gitOpsModeEnabled={gitOpsModeEnabled}
          listPath={listPath}
          generated={{
            type: profile.type,
            contents: profile.content,
            name: edits.name ?? nameFromAI,
            description:
              edits.description ?? nameDescription?.description ?? "",
            isNamePending:
              edits.name === undefined &&
              !profile.name &&
              nameDescription === undefined,
            isDescriptionPending:
              edits.description === undefined && nameDescription === undefined,
            targets,
          }}
          onTargetsChange={setTargets}
          aboveEditor={
            deliveryNotes ? (
              <DeliveryNotesBanner notes={deliveryNotes} />
            ) : undefined
          }
          renderBelowEditor={({ isSubmitting }) => (
            <PromptBox
              value={instructions}
              onChange={setInstructions}
              action={renderRetryButton(isSubmitting)}
            />
          )}
        />
      );
    }

    // In flight: placeholders, the progress step and Stop.
    if (status === "generating") {
      return (
        <div className={baseClass}>
          <GeneratedProfileSummary
            name={edits.name ?? nameDescription?.name ?? ""}
            description={
              edits.description ?? nameDescription?.description ?? ""
            }
            isNamePending={
              edits.name === undefined && nameDescription === undefined
            }
            isDescriptionPending={
              edits.description === undefined && nameDescription === undefined
            }
            onChangeName={(name) => setEdits((prev) => ({ ...prev, name }))}
            onChangeDescription={(description) =>
              setEdits((prev) => ({ ...prev, description }))
            }
          />
          <div
            className={`${baseClass}__editor-placeholder`}
            data-testid="editor-placeholder"
            aria-hidden
          />
          <div className={`${baseClass}__progress`} aria-live="polite">
            <Spinner size="x-small" centered={false} delay={0} />
            <span>{GENERATION_STEP_LABELS[step]}</span>
          </div>
          <PromptBox
            value={instructions}
            readOnly
            action={
              <TooltipWrapper
                tipContent="Stop"
                position="top"
                showArrow
                tipOffset={ACTION_TIP_OFFSET}
                tooltipClass={`${baseClass}__action-tip`}
                underline={false}
              >
                <Button
                  variant="alert"
                  ariaLabel="Stop"
                  className={`${baseClass}__stop ${baseClass}__action-button`}
                  onClick={generation.stop}
                >
                  <span className={`${baseClass}__stop-square`} />
                </Button>
              </TooltipWrapper>
            }
          />
          <ProfileBottomBar
            targetType={targets.targetType}
            fleetName={teamName}
            onEditTargets={
              isPremiumTier ? () => setShowEditTargetsModal(true) : undefined
            }
            submitButton={<Button disabled>Add profile</Button>}
          />
        </div>
      );
    }

    // The instructions, with the last error if there was one.
    return (
      <div className={baseClass}>
        <h1>Add profile</h1>
        {isPremiumTier && teamName && (
          <p className={`${baseClass}__fleet`}>
            Adding profile for <b>{teamName}</b>.
          </p>
        )}
        <DropdownWrapper
          label="Platform"
          name="platform"
          className={`${baseClass}__platform`}
          options={platformOptions}
          value={platform}
          onChange={(option) =>
            setPlatform(option?.value as AutofillConfigProfilePlatform)
          }
        />
        <FormField label="Instructions" name="instructions">
          <PromptBox
            value={instructions}
            onChange={setInstructions}
            action={renderSendButton("Generate profile", onGenerate)}
          />
        </FormField>
        {status === "error" && error && <ErrorBanner error={error} />}
        {renderCreateManually()}
      </div>
    );
  };

  return (
    <>
      {renderView()}
      {/* Outside the views, so a profile arriving mid-edit doesn't close it;
          the review form picks up what's chosen here. */}
      {showEditTargetsModal && (
        <EditTargetsModal
          fleetId={teamId}
          targets={targets}
          onAddLabel={() => router.push(PATHS.LABEL_NEW_DYNAMIC)}
          onDone={(newTargets) => {
            setTargets(newTargets);
            setShowEditTargetsModal(false);
          }}
          onExit={() => setShowEditTargetsModal(false)}
        />
      )}
    </>
  );
};

export default AIProfileGenerator;
