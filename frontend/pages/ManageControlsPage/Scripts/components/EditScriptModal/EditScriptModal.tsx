import classnames from "classnames";
import React, { useContext, useState } from "react";
import { useQuery } from "react-query";
import { useDebouncedCallback } from "use-debounce";

import Button from "components/buttons/Button";
import DataError from "components/DataError";
import Editor, { EditorMode } from "components/Editor";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import Spinner from "components/Spinner";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import useGitOpsMode from "hooks/useGitOpsMode";
import { ScriptContent } from "interfaces/script";
import RunScriptHelpText from "pages/hosts/components/ScriptDetailsModal/RunScriptHelpText";
import scriptAPI from "services/entities/scripts";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

import { getErrorMessage } from "../ScriptUploadModal/helpers";

const baseClass = "edit-script-modal";

interface IWarningModal {
  onExit: () => void;
  onSave: () => void;
  scriptName: string;
  isSubmitting: boolean;
}
const WarningModal = ({
  onExit,
  onSave,
  scriptName,
  isSubmitting,
}: IWarningModal) => {
  return (
    <Modal
      className={`${baseClass}__warning`}
      title="Save changes?"
      onExit={onExit}
    >
      <p>
        The changes you are making will cancel any pending script runs for{" "}
        <b>{scriptName}</b>.<br />
        <br />
        If this script is currently running on a host, it will complete, but
        results won&apos;t appear in Fleet. <br />
        <br />
        You cannot undo this action.
      </p>
      <div className="modal-cta-wrap">
        <Button
          type="button"
          onClick={onSave}
          className="save-loading"
          isLoading={isSubmitting}
        >
          Save
        </Button>
        <Button onClick={onExit} variant="secondary">
          Cancel
        </Button>
      </div>
    </Modal>
  );
};

interface IEditScriptModal {
  onExit: () => void;
  scriptId: number;
  scriptName: string;
}

const validate = (scriptContent: string) => {
  if (scriptContent.trim() === "") {
    return "Script cannot be empty";
  }
  return null;
};

const EditScriptModal = ({
  scriptId,
  scriptName,
  onExit,
}: IEditScriptModal) => {
  const {
    currentTeam,
    isGlobalAdmin,
    isAnyTeamAdmin,
    isGlobalMaintainer,
    isAnyTeamMaintainer,
    isTeamTechnician,
    isGlobalTechnician,
  } = useContext(AppContext);
  const { gitOpsModeEnabled } = useGitOpsMode();

  const isTechnician = !!isTeamTechnician || !!isGlobalTechnician;

  const canRunScripts = !!(
    isGlobalAdmin ||
    isAnyTeamAdmin ||
    isGlobalMaintainer ||
    isAnyTeamMaintainer
  );

  // Editable script content
  const [scriptFormData, setScriptFormData] = useState("");
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const [showConfirmChanges, setShowConfirmChanges] = useState(false);

  const {
    data: curScriptContent,
    error: isSelectedScriptContentError,
    isLoading: isLoadingSelectedScriptContent,
  } = useQuery<ScriptContent, Error>(
    [scriptId],
    () => scriptAPI.downloadScript(scriptId),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      onSuccess: (curScriptContent_) => {
        setScriptFormData(curScriptContent_);
      },
    }
  );

  // 3s pause after the last keystroke surfaces the error without flashing
  // mid-edit. Blur and submit still validate immediately.
  const debounceValidate = useDebouncedCallback((value: string) => {
    setFormError(validate(value));
  }, 3000);

  const onChange = (value: string) => {
    setScriptFormData(value);
    if (formError) {
      setFormError(null);
    }
    debounceValidate(value);
  };

  const onBlur = () => {
    // Blur-time validation runs now; drop the pending debounced copy so it
    // can't fire after the user refocuses and clears the error.
    debounceValidate.cancel();
    setFormError(validate(scriptFormData));
  };

  const onSave = async () => {
    const err = validate(scriptFormData);
    setFormError(err);
    if (err || isSubmitting) {
      return;
    }
    // if contents have changed and not already showing the warning modal
    if (curScriptContent !== scriptFormData && !showConfirmChanges) {
      setShowConfirmChanges(true);
      return;
    }
    // show warning modal and abort this call
    try {
      setIsSubmitting(true);
      await scriptAPI.updateScript(scriptId, scriptFormData, scriptName);
      notify.success("Successfully saved script.");
      onExit();
    } catch (e) {
      notify.error(getErrorMessage(e), { response: e });
    } finally {
      setIsSubmitting(false);
      setShowConfirmChanges(false);
    }
  };

  const onSubmit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    onSave();
  };

  const renderContent = () => {
    if (isLoadingSelectedScriptContent) {
      return <Spinner />;
    }

    if (isSelectedScriptContentError) {
      return <DataError description="Close this modal and try again." />;
    }

    // Set editing mode based on the file extension.
    let mode: EditorMode = "sh";
    if (scriptName.match(/\.ps1$/i)) {
      mode = "powershell";
    } else if (scriptName.match(/\.py$/i)) {
      mode = "python";
    }

    return (
      <>
        <form onSubmit={onSubmit}>
          <Editor
            mode={mode}
            error={formError}
            label="Script"
            onBlur={onBlur}
            onChange={onChange}
            value={scriptFormData}
            readOnly={gitOpsModeEnabled}
          />
          <RunScriptHelpText
            className="form-field__help-text"
            isTechnician={isTechnician}
            canRunScripts={canRunScripts}
            teamId={currentTeam?.id}
          />
        </form>
        {canRunScripts && (
          <ModalFooter
            primaryButtons={
              <>
                <Button onClick={onExit} variant="secondary">
                  Cancel
                </Button>
                <GitOpsModeTooltipWrapper
                  renderChildren={(gitopsEnabled) => {
                    return (
                      <Button
                        onClick={onSave}
                        isLoading={isSubmitting}
                        disabled={gitopsEnabled || isSubmitting}
                      >
                        Save
                      </Button>
                    );
                  }}
                />
              </>
            }
          />
        )}
      </>
    );
  };

  const classes = classnames(baseClass, {
    [`${baseClass}__hide-main`]: !!showConfirmChanges,
  });
  return (
    <>
      <Modal
        className={classes}
        title={scriptName}
        width="large"
        onExit={onExit}
      >
        {renderContent()}
      </Modal>
      {!!showConfirmChanges && (
        <WarningModal
          onExit={() => setShowConfirmChanges(false)}
          onSave={onSave}
          scriptName={scriptName}
          isSubmitting={isSubmitting}
        />
      )}
    </>
  );
};

export default EditScriptModal;
