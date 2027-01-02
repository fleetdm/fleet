package service

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	authzctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/installersize"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	platform_logging "github.com/fleetdm/fleet/v4/server/platform/logging"

	"github.com/fleetdm/fleet/v4/server/ptr"
)

type uploadSoftwareInstallerRequest struct {
	File              *multipart.FileHeader
	StagedUploadID    string
	Filename          string
	TeamID            *uint
	TitleID           *uint
	InstallScript     string
	PreInstallQuery   string
	PostInstallScript string
	SelfService       bool
	UninstallScript   string
	LabelsIncludeAny  []string
	LabelsExcludeAny  []string
	LabelsIncludeAll  []string
	AutomaticInstall  bool
	// Configuration is the in-house app's managed app configuration as raw XML bytes (iOS / iPadOS only).
	Configuration []byte
}

type updateSoftwareInstallerRequest struct {
	TitleID uint `url:"id"`
	// PackageID is the package id from the per-item URL; nil on the deprecated route.
	PackageID *uint
	// InstallerID selects which package to edit on the deprecated route; required when the title has multiple.
	InstallerID       *uint
	File              *multipart.FileHeader
	StagedUploadID    string
	Filename          string
	TeamID            *uint
	InstallScript     *string
	PreInstallQuery   *string
	PostInstallScript *string
	UninstallScript   *string
	SelfService       *bool
	LabelsIncludeAny  []string
	LabelsExcludeAny  []string
	LabelsIncludeAll  []string
	Categories        []string
	DisplayName       *string
	// Version pins a Fleet-maintained app to a cached version; empty means "Latest", omitted leaves it unchanged.
	Version *string
	// Configuration is the in-house app's managed app configuration as raw XML bytes (iOS / iPadOS only). nil means leave unchanged.
	Configuration []byte
	// Patch creates or keeps the title's patch policy when true and deletes it when false. Omitted leaves it unchanged. FMA-only.
	Patch *bool
	// PatchWhenClosed skips the install while the app is open. Omitted leaves it unchanged. FMA-only.
	PatchWhenClosed *bool
	// NotifyBeforePatching skips the install while the app is open and notifies the end user an hour
	// before the patch is forced. Omitted leaves it unchanged. FMA-only.
	NotifyBeforePatching *bool
	// PatchDeadline skips the install while the app is open and notifies the end user an hour
	// before the fleet's next patch deadline. Omitted leaves it unchanged. FMA-only.
	PatchDeadline *bool
}

type uploadSoftwareInstallerResponse struct {
	// Package and SoftwarePackage carry the same installer; SoftwarePackage is the
	// deprecated alias.
	Package         *fleet.SoftwareInstaller `json:"package,omitempty"`
	SoftwarePackage *fleet.SoftwareInstaller `json:"software_package,omitempty"`
	Err             error                    `json:"error,omitempty"`
}

// TODO: Per-fleet authorization still runs after parsing because fleet_id is in the body.
func (updateSoftwareInstallerRequest) DecodeRequest(ctx context.Context, r *http.Request) (interface{}, error) {
	decoded := updateSoftwareInstallerRequest{}

	// populate software title ID since we're overriding the decoder that would do it for us
	titleID, err := uint32FromRequest(r, "id")
	if err != nil {
		return nil, endpointer.BadRequestErr("IntFromRequest", err)
	}
	decoded.TitleID = uint(titleID)
	if packageID, err := uint32FromRequest(r, "package_id"); err == nil {
		decoded.PackageID = new(uint(packageID))
	} else if !errors.Is(err, endpointer.ErrBadRoute) {
		return nil, endpointer.BadRequestErr("IntFromRequest", err)
	}

	maxInstallerSize := installersize.FromContext(ctx)
	err = parseMultipartForm(r)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, &fleet.BadRequestError{
				Message: fmt.Sprintf("The maximum file size is %s.", installersize.Human(maxInstallerSize)),
				// NOTE: Not wrapping `InternalErr: err` to prevent caller of DecodeRequest from returning a generic HTTP 413.
			}
		}
		var nerr net.Error
		if errors.As(err, &nerr) && nerr.Timeout() {
			return nil, fleet.NewUserMessageError(
				ctxerr.New(ctx, "Couldn't add. Please ensure your internet connection speed is sufficient and stable."),
				http.StatusRequestTimeout,
			)
		}
		return nil, &fleet.BadRequestError{
			Message:     "failed to parse multipart form: " + err.Error(),
			InternalErr: err,
		}
	}

	// unlike for uploadSoftwareInstallerRequest, every field is optional, including the file upload
	if r.MultipartForm.File["software"] != nil || len(r.MultipartForm.File["software"]) > 0 {
		decoded.File = r.MultipartForm.File["software"][0]
		if decoded.File.Size > maxInstallerSize {
			// Should never happen here since the request's body is limited to the maximum size.
			return nil, &fleet.BadRequestError{
				Message: fmt.Sprintf("The maximum file size is %s.", installersize.Human(maxInstallerSize)),
			}
		}
	}
	if decoded.StagedUploadID, decoded.Filename, err = decodeStagedUploadFields(r.MultipartForm, "software"); err != nil {
		return nil, err
	}

	// default is no team
	val, ok := r.Form["fleet_id"]
	if ok {
		fleetID, err := strconv.ParseUint(val[0], 10, 32)
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("Invalid fleet_id: %s", val[0])}
		}
		decoded.TeamID = ptr.Uint(uint(fleetID))
	}

	// The per-item URL names the package, so the deprecated installer_id field is ignored there.
	if idVal, ok := r.MultipartForm.Value["installer_id"]; decoded.PackageID == nil && ok && len(idVal) > 0 && idVal[0] != "" {
		parsedInstallerID, err := strconv.ParseUint(idVal[0], 10, 32)
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("Invalid installer_id: %s", idVal[0])}
		}
		installerID := uint(parsedInstallerID)
		decoded.InstallerID = &installerID
	}

	installScriptMultipart, ok := r.MultipartForm.Value["install_script"]
	if ok && len(installScriptMultipart) > 0 {
		decoded.InstallScript = &installScriptMultipart[0]
	}

	preinstallQueryMultipart, ok := r.MultipartForm.Value["pre_install_query"]
	if ok && len(preinstallQueryMultipart) > 0 {
		decoded.PreInstallQuery = &preinstallQueryMultipart[0]
	}

	postInstallScriptMultipart, ok := r.MultipartForm.Value["post_install_script"]
	if ok && len(postInstallScriptMultipart) > 0 {
		decoded.PostInstallScript = &postInstallScriptMultipart[0]
	}

	uninstallScriptMultipart, ok := r.MultipartForm.Value["uninstall_script"]
	if ok && len(uninstallScriptMultipart) > 0 {
		decoded.UninstallScript = &uninstallScriptMultipart[0]
	}

	if cfg, ok := r.MultipartForm.Value["configuration"]; ok && len(cfg) > 0 {
		decoded.Configuration = []byte(cfg[0])
	}

	// Only set Version when the field is present, so an omitted field stays nil and an empty value means "Latest".
	if versionMultipart, ok := r.MultipartForm.Value["version"]; ok && len(versionMultipart) > 0 {
		decoded.Version = &versionMultipart[0]
	}

	if patchVal, ok := r.MultipartForm.Value["patch"]; ok && len(patchVal) > 0 && patchVal[0] != "" {
		parsed, err := strconv.ParseBool(patchVal[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode patch bool in multipart form: %s", err.Error())}
		}
		decoded.Patch = &parsed
	}

	if patchWhenClosedVal, ok := r.MultipartForm.Value["patch_when_closed"]; ok && len(patchWhenClosedVal) > 0 && patchWhenClosedVal[0] != "" {
		parsed, err := strconv.ParseBool(patchWhenClosedVal[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode patch_when_closed bool in multipart form: %s", err.Error())}
		}
		decoded.PatchWhenClosed = &parsed
	}

	if notifyBeforePatchingVal, ok := r.MultipartForm.Value["notify_before_patching"]; ok && len(notifyBeforePatchingVal) > 0 && notifyBeforePatchingVal[0] != "" {
		parsed, err := strconv.ParseBool(notifyBeforePatchingVal[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode notify_before_patching bool in multipart form: %s", err.Error())}
		}
		decoded.NotifyBeforePatching = &parsed
	}

	if patchDeadlineVal, ok := r.MultipartForm.Value["patch_deadline"]; ok && len(patchDeadlineVal) > 0 && patchDeadlineVal[0] != "" {
		parsed, err := strconv.ParseBool(patchDeadlineVal[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode patch_deadline bool in multipart form: %s", err.Error())}
		}
		decoded.PatchDeadline = &parsed
	}

	val, ok = r.MultipartForm.Value["self_service"]
	if ok && len(val) > 0 && val[0] != "" {
		parsed, err := strconv.ParseBool(val[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode self_service bool in multipart form: %s", err.Error())}
		}
		decoded.SelfService = &parsed
	}

	// decode labels and categories
	var inclAny, exclAny, inclAll, categories []string
	var existsInclAny, existsExclAny, existsInclAll, existsCategories bool

	inclAny, existsInclAny = r.MultipartForm.Value[string(fleet.LabelsIncludeAny)]
	switch {
	case !existsInclAny:
		decoded.LabelsIncludeAny = nil
	case len(inclAny) == 1 && inclAny[0] == "":
		decoded.LabelsIncludeAny = []string{}
	default:
		decoded.LabelsIncludeAny = inclAny
	}

	exclAny, existsExclAny = r.MultipartForm.Value[string(fleet.LabelsExcludeAny)]
	switch {
	case !existsExclAny:
		decoded.LabelsExcludeAny = nil
	case len(exclAny) == 1 && exclAny[0] == "":
		decoded.LabelsExcludeAny = []string{}
	default:
		decoded.LabelsExcludeAny = exclAny
	}

	inclAll, existsInclAll = r.MultipartForm.Value[string(fleet.LabelsIncludeAll)]
	switch {
	case !existsInclAll:
		decoded.LabelsIncludeAll = nil
	case len(inclAll) == 1 && inclAll[0] == "":
		decoded.LabelsIncludeAll = []string{}
	default:
		decoded.LabelsIncludeAll = inclAll
	}

	categories, existsCategories = r.MultipartForm.Value["categories"]
	switch {
	case !existsCategories:
		decoded.Categories = nil
	case len(categories) == 1 && categories[0] == "":
		decoded.Categories = []string{}
	default:
		decoded.Categories = categories
	}

	displayNameMultiPart, existsDisplayName := r.MultipartForm.Value["display_name"]
	if existsDisplayName && len(displayNameMultiPart) > 0 {
		decoded.DisplayName = ptr.String(displayNameMultiPart[0])
		// Count characters, not bytes: the column is a utf8mb4 VARCHAR(255),
		// and Japanese or accented names take several bytes per character.
		if utf8.RuneCountInString(*decoded.DisplayName) > fleet.SoftwareTitleDisplayNameMaxLength {
			return nil, &fleet.BadRequestError{
				Message: "The maximum display name length is 255 characters.",
			}
		}
	}

	// Check if scripts are base64 encoded (to bypass WAF rules that block script patterns)
	if isScriptsEncoded(r) {
		if decoded.InstallScript != nil {
			decodedScript, err := decodeBase64Script(*decoded.InstallScript)
			if err != nil {
				return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for install_script"}
			}
			decoded.InstallScript = &decodedScript
		}
		if decoded.UninstallScript != nil {
			decodedScript, err := decodeBase64Script(*decoded.UninstallScript)
			if err != nil {
				return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for uninstall_script"}
			}
			decoded.UninstallScript = &decodedScript
		}
		if decoded.PreInstallQuery != nil {
			decodedScript, err := decodeBase64Script(*decoded.PreInstallQuery)
			if err != nil {
				return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for pre_install_query"}
			}
			decoded.PreInstallQuery = &decodedScript
		}
		if decoded.PostInstallScript != nil {
			decodedScript, err := decodeBase64Script(*decoded.PostInstallScript)
			if err != nil {
				return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for post_install_script"}
			}
			decoded.PostInstallScript = &decodedScript
		}
	}

	return &decoded, nil
}

func updateSoftwareInstallerEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*updateSoftwareInstallerRequest)

	installerID := req.PackageID
	if installerID == nil {
		installerID = req.InstallerID
		logDeprecatedSoftwarePath(ctx, "PATCH /software/titles/:id/package",
			"PATCH /software/titles/:software_title_id/packages/:package_id")
	}
	payload := &fleet.UpdateSoftwareInstallerPayload{
		TitleID:              req.TitleID,
		InstallerID:          ptr.ValOrZero(installerID),
		InstallerIDInPath:    req.PackageID != nil,
		TeamID:               req.TeamID,
		InstallScript:        req.InstallScript,
		PreInstallQuery:      req.PreInstallQuery,
		PostInstallScript:    req.PostInstallScript,
		UninstallScript:      req.UninstallScript,
		SelfService:          req.SelfService,
		LabelsIncludeAny:     req.LabelsIncludeAny,
		LabelsExcludeAny:     req.LabelsExcludeAny,
		LabelsIncludeAll:     req.LabelsIncludeAll,
		Categories:           req.Categories,
		DisplayName:          req.DisplayName,
		Configuration:        req.Configuration,
		PinnedVersion:        req.Version,
		Patch:                req.Patch,
		PatchWhenClosed:      req.PatchWhenClosed,
		NotifyBeforePatching: req.NotifyBeforePatching,
		PatchDeadline:        req.PatchDeadline,
	}
	if req.File != nil {
		ff, err := req.File.Open()
		if err != nil {
			return uploadSoftwareInstallerResponse{Err: err}, nil
		}
		defer ff.Close()

		tfr, err := fleet.NewTempFileReader(ff, nil)
		if err != nil {
			return uploadSoftwareInstallerResponse{Err: err}, nil
		}
		defer tfr.Close()

		payload.InstallerFile = tfr
		payload.Filename = req.File.Filename
	}
	if req.StagedUploadID != "" {
		payload.StagedUploadID = req.StagedUploadID
		payload.Filename = req.Filename
	}

	installer, err := svc.UpdateSoftwareInstaller(ctx, payload)
	if err != nil {
		return uploadSoftwareInstallerResponse{Err: err}, nil
	}

	return getSoftwareInstallerResponse{Package: installer, SoftwareInstaller: installer}, nil
}

func (svc *Service) UpdateSoftwareInstaller(ctx context.Context, payload *fleet.UpdateSoftwareInstallerPayload) (*fleet.SoftwareInstaller, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

// TODO: Per-fleet authorization still runs after parsing because fleet_id is in the body.
func (uploadSoftwareInstallerRequest) DecodeRequest(ctx context.Context, r *http.Request) (interface{}, error) {
	decoded := uploadSoftwareInstallerRequest{}

	maxInstallerSize := installersize.FromContext(ctx)
	err := parseMultipartForm(r)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, &fleet.BadRequestError{
				Message: fmt.Sprintf("The maximum file size is %s.", installersize.Human(maxInstallerSize)),
				// NOTE: Not wrapping `InternalErr: err` to prevent caller of DecodeRequest from returning a generic HTTP 413.
			}
		}
		var nerr net.Error
		if errors.As(err, &nerr) && nerr.Timeout() {
			return nil, fleet.NewUserMessageError(
				ctxerr.New(ctx, "Couldn't add. Please ensure your internet connection speed is sufficient and stable."),
				http.StatusRequestTimeout,
			)
		}
		return nil, &fleet.BadRequestError{
			Message:     "failed to parse multipart form: " + err.Error(),
			InternalErr: err,
		}
	}

	if decoded.StagedUploadID, decoded.Filename, err = decodeStagedUploadFields(r.MultipartForm, "software"); err != nil {
		return nil, err
	}
	if decoded.StagedUploadID == "" {
		if len(r.MultipartForm.File["software"]) == 0 {
			return nil, &fleet.BadRequestError{
				Message:     "software multipart field is required",
				InternalErr: err,
			}
		}
		decoded.File = r.MultipartForm.File["software"][0]
		decoded.Filename = decoded.File.Filename
		if decoded.File.Size > maxInstallerSize {
			// Should never happen here since the request's body is limited to the
			// maximum size.
			return nil, &fleet.BadRequestError{
				Message: fmt.Sprintf("The maximum file size is %s.", installersize.Human(maxInstallerSize)),
			}
		}
	}

	// default is no team
	val, ok := r.Form["fleet_id"]
	if ok {
		fleetID, err := strconv.ParseUint(val[0], 10, 32)
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("Invalid fleet_id: %s", val[0])}
		}
		decoded.TeamID = ptr.Uint(uint(fleetID))
	}

	if v, ok := r.MultipartForm.Value["software_title_id"]; ok && len(v) > 0 && v[0] != "" {
		parsedTitleID, err := strconv.ParseUint(v[0], 10, 32)
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("Invalid software_title_id: %s", v[0])}
		}
		titleID := uint(parsedTitleID)
		decoded.TitleID = &titleID
	}

	val, ok = r.MultipartForm.Value["install_script"]
	if ok && len(val) > 0 {
		decoded.InstallScript = val[0]
	}

	val, ok = r.MultipartForm.Value["uninstall_script"]
	if ok && len(val) > 0 {
		decoded.UninstallScript = val[0]
	}

	val, ok = r.MultipartForm.Value["pre_install_query"]
	if ok && len(val) > 0 {
		decoded.PreInstallQuery = val[0]
	}

	val, ok = r.MultipartForm.Value["post_install_script"]
	if ok && len(val) > 0 {
		decoded.PostInstallScript = val[0]
	}

	if cfg, ok := r.MultipartForm.Value["configuration"]; ok && len(cfg) > 0 {
		decoded.Configuration = []byte(cfg[0])
	}

	val, ok = r.MultipartForm.Value["self_service"]
	if ok && len(val) > 0 && val[0] != "" {
		parsed, err := strconv.ParseBool(val[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode self_service bool in multipart form: %s", err.Error())}
		}
		decoded.SelfService = parsed
	}

	// decode labels
	var inclAny, exclAny, inclAll []string
	var existsInclAny, existsExclAny, existsInclAll bool

	inclAny, existsInclAny = r.MultipartForm.Value[string(fleet.LabelsIncludeAny)]
	switch {
	case !existsInclAny:
		decoded.LabelsIncludeAny = nil
	case len(inclAny) == 1 && inclAny[0] == "":
		decoded.LabelsIncludeAny = []string{}
	default:
		decoded.LabelsIncludeAny = inclAny
	}

	exclAny, existsExclAny = r.MultipartForm.Value[string(fleet.LabelsExcludeAny)]
	switch {
	case !existsExclAny:
		decoded.LabelsExcludeAny = nil
	case len(exclAny) == 1 && exclAny[0] == "":
		decoded.LabelsExcludeAny = []string{}
	default:
		decoded.LabelsExcludeAny = exclAny
	}

	inclAll, existsInclAll = r.MultipartForm.Value[string(fleet.LabelsIncludeAll)]
	switch {
	case !existsInclAll:
		decoded.LabelsIncludeAll = nil
	case len(inclAll) == 1 && inclAll[0] == "":
		decoded.LabelsIncludeAll = []string{}
	default:
		decoded.LabelsIncludeAll = inclAll
	}

	val, ok = r.MultipartForm.Value["automatic_install"]
	if ok && len(val) > 0 && val[0] != "" {
		parsed, err := strconv.ParseBool(val[0])
		if err != nil {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("failed to decode automatic_install bool in multipart form: %s", err.Error())}
		}
		decoded.AutomaticInstall = parsed
	}

	// Check if scripts are base64 encoded (to bypass WAF rules that block script patterns)
	if isScriptsEncoded(r) {
		var err error
		if decoded.InstallScript, err = decodeBase64Script(decoded.InstallScript); err != nil {
			return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for install_script"}
		}
		if decoded.UninstallScript, err = decodeBase64Script(decoded.UninstallScript); err != nil {
			return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for uninstall_script"}
		}
		if decoded.PreInstallQuery, err = decodeBase64Script(decoded.PreInstallQuery); err != nil {
			return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for pre_install_query"}
		}
		if decoded.PostInstallScript, err = decodeBase64Script(decoded.PostInstallScript); err != nil {
			return nil, &fleet.BadRequestError{Message: "invalid base64 encoding for post_install_script"}
		}
	}

	return &decoded, nil
}

func (r uploadSoftwareInstallerResponse) Error() error { return r.Err }

func uploadSoftwareInstallerEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*uploadSoftwareInstallerRequest)
	var tfr *fleet.TempFileReader
	if req.File != nil {
		ff, err := req.File.Open()
		if err != nil {
			return uploadSoftwareInstallerResponse{Err: err}, nil
		}
		defer ff.Close()

		tfr, err = fleet.NewTempFileReader(ff, nil)
		if err != nil {
			return uploadSoftwareInstallerResponse{Err: err}, nil
		}
		defer tfr.Close()
	}

	payload := &fleet.UploadSoftwareInstallerPayload{
		TeamID:            req.TeamID,
		TitleID:           req.TitleID,
		InstallScript:     req.InstallScript,
		PreInstallQuery:   req.PreInstallQuery,
		PostInstallScript: req.PostInstallScript,
		InstallerFile:     tfr,
		StagedUploadID:    req.StagedUploadID,
		Filename:          req.Filename,
		SelfService:       req.SelfService,
		UninstallScript:   req.UninstallScript,
		LabelsIncludeAny:  req.LabelsIncludeAny,
		LabelsExcludeAny:  req.LabelsExcludeAny,
		LabelsIncludeAll:  req.LabelsIncludeAll,
		AutomaticInstall:  req.AutomaticInstall,
		Configuration:     req.Configuration,
	}

	installer, err := svc.UploadSoftwareInstaller(ctx, payload)
	if err != nil {
		return uploadSoftwareInstallerResponse{Err: err}, nil
	}

	return &uploadSoftwareInstallerResponse{Package: installer, SoftwarePackage: installer}, nil
}

// decodeStagedUploadFields reads the upload_id and filename parts that stand in
// for an uploaded file.
func decodeStagedUploadFields(form *multipart.Form, fileField string) (uploadID, filename string, err error) {
	if v := form.Value["upload_id"]; len(v) > 0 {
		uploadID = v[0]
	}
	if uploadID == "" {
		return "", "", nil
	}
	if len(form.File[fileField]) > 0 {
		return "", "", &fleet.BadRequestError{Message: fmt.Sprintf("only one of %s or upload_id can be provided", fileField)}
	}
	if v := form.Value["filename"]; len(v) > 0 && v[0] != "" {
		filename = filepath.Base(v[0])
	}
	if filename == "" {
		return "", "", &fleet.BadRequestError{Message: "filename multipart field is required with upload_id"}
	}
	return uploadID, filename, nil
}

func (svc *Service) UploadSoftwareInstaller(ctx context.Context, payload *fleet.UploadSoftwareInstallerPayload) (*fleet.SoftwareInstaller, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

type deleteSoftwareInstallerRequest struct {
	TeamID *uint `query:"fleet_id"`
	// InstallerID deletes one package; omitted deletes all of the title's packages.
	InstallerID *uint `query:"installer_id,optional"`
	// VersionID deletes one App Store app version, omitting it deletes every version of the title.
	VersionID *uint `query:"version_id,optional"`
	TitleID   uint  `url:"title_id"`
	// PackageID and AppStoreAppVersionID come from the per-item URLs and override the query selectors; nil on the
	// deprecated route.
	PackageID            *uint `url:"package_id,optional" json:"-"`
	AppStoreAppVersionID *uint `url:"version_id,optional" json:"-"`
}

type deleteSoftwareInstallerResponse struct {
	Err error `json:"error,omitempty"`
}

func (r deleteSoftwareInstallerResponse) Error() error { return r.Err }
func (r deleteSoftwareInstallerResponse) Status() int  { return http.StatusNoContent }

func deleteSoftwareInstallerEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*deleteSoftwareInstallerRequest)
	installerID, versionID := req.InstallerID, req.VersionID
	switch {
	case req.PackageID != nil:
		installerID, versionID = req.PackageID, nil
	case req.AppStoreAppVersionID != nil:
		installerID, versionID = nil, req.AppStoreAppVersionID
	case versionID != nil:
		logDeprecatedSoftwarePath(ctx, "DELETE /software/titles/:software_title_id/available_for_install",
			"DELETE /software/titles/:software_title_id/app_store_apps/:version_id")
	default:
		logDeprecatedAmbiguousSoftwarePath(ctx, "DELETE /software/titles/:software_title_id/available_for_install",
			"DELETE /software/titles/:software_title_id/packages/:package_id",
			"DELETE /software/titles/:software_title_id/app_store_apps/:version_id")
	}
	err := svc.DeleteSoftwareInstaller(ctx, req.TitleID, req.TeamID, installerID, versionID)
	if err != nil {
		return deleteSoftwareInstallerResponse{Err: err}, nil
	}
	return deleteSoftwareInstallerResponse{}, nil
}

// logDeprecatedSoftwarePath warns that a request used a title-level software URL replaced by a per-item URL.
func logDeprecatedSoftwarePath(ctx context.Context, deprecatedPath, path string) {
	if platform_logging.TopicEnabled(platform_logging.DeprecatedFieldTopic) {
		logging.WithLevel(ctx, slog.LevelWarn)
		logging.WithExtras(ctx,
			"deprecated_path", deprecatedPath,
			"deprecation_warning", fmt.Sprintf("The %q endpoint is deprecated. Use %q instead.", deprecatedPath, path),
		)
	}
}

func logDeprecatedAmbiguousSoftwarePath(ctx context.Context, deprecatedPath string, packagePath string, appStoreAppPath string) {
	if platform_logging.TopicEnabled(platform_logging.DeprecatedFieldTopic) {
		logging.WithLevel(ctx, slog.LevelWarn)
		logging.WithExtras(ctx,
			"deprecated_path", deprecatedPath,
			"deprecation_warning", fmt.Sprintf("The %q endpoint is deprecated. Use %q for Fleet-maintained apps, custom packages, and in-house apps, or %q for App Store apps.",
				deprecatedPath, packagePath, appStoreAppPath),
		)
	}
}

// logDeprecatedQueryParam warns that a request used a deprecated query-param name
// that is kept working as an alias for the new one.
func logDeprecatedQueryParam(ctx context.Context, deprecated, replacement string) {
	if platform_logging.TopicEnabled(platform_logging.DeprecatedFieldTopic) {
		logging.WithLevel(ctx, slog.LevelWarn)
		logging.WithExtras(ctx,
			"deprecated_parameter", deprecated,
			"deprecation_warning", fmt.Sprintf("The %q parameter is deprecated. Use %q instead.", deprecated, replacement),
		)
	}
}

func (svc *Service) DeleteSoftwareInstaller(ctx context.Context, titleID uint, teamID *uint, installerID *uint, appStoreAppVersionID *uint) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

type getSoftwareInstallerRequest struct {
	Alt string `query:"alt,optional"`
	// TeamID is required. Kept as *uint so a missing query parameter returns a
	// validation error instead of matching team 0.
	TeamID  *uint `query:"fleet_id"`
	TitleID uint  `url:"title_id"`
	// InstallerID pins the download to a specific package on a multi-package
	// title. Omit for single-package titles or to fall back to the first-added
	// package.
	InstallerID *uint `query:"installer_id,optional"`
	// PackageID is the new name for InstallerID. One of them (not both) may be set.
	PackageID *uint `query:"package_id,optional"`
}

// resolvePackageID picks between the installer_id and package_id aliases. Both
// set returns 400; the old name alone logs a deprecation warning.
func (r *getSoftwareInstallerRequest) resolvePackageID(ctx context.Context) (*uint, error) {
	if r.InstallerID != nil && r.PackageID != nil {
		return nil, &fleet.BadRequestError{
			Message: "Conflicting parameters: cannot specify both `installer_id` (deprecated) and `package_id` in the same request",
		}
	}
	if r.PackageID != nil {
		return r.PackageID, nil
	}
	if r.InstallerID != nil {
		logDeprecatedQueryParam(ctx, "installer_id", "package_id")
		return r.InstallerID, nil
	}
	return nil, nil
}

type downloadSoftwareInstallerRequest struct {
	TitleID uint   `url:"title_id"`
	Token   string `url:"token"`
}

type getSoftwarePackageRequest struct {
	Alt       string `query:"alt,optional"`
	TeamID    *uint  `query:"fleet_id"`
	TitleID   uint   `url:"title_id"`
	PackageID uint   `url:"package_id"`
}

func getSoftwareInstallerEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getSoftwareInstallerRequest)

	logDeprecatedSoftwarePath(ctx, "GET /software/titles/:id/package", "GET /software/titles/:software_title_id/packages/:package_id")
	installerID, err := req.resolvePackageID(ctx)
	if err != nil {
		// skipauth: request-shape conflict is a 400 before an authz check is applicable.
		if az, ok := authzctx.FromContext(ctx); ok {
			az.SetChecked()
		}
		return orbitDownloadSoftwareInstallerResponse{Err: err}, nil
	}
	payload, err := svc.DownloadSoftwareInstaller(ctx, false, req.Alt, req.TitleID, req.TeamID, installerID)
	if err != nil {
		return orbitDownloadSoftwareInstallerResponse{Err: err}, nil
	}

	return orbitDownloadSoftwareInstallerResponse{payload: payload}, nil
}

func getSoftwareInstallerTokenEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getSoftwareInstallerRequest)

	logDeprecatedSoftwarePath(ctx, "POST /software/titles/:software_title_id/package/token",
		"POST /software/titles/:software_title_id/packages/:package_id/token")
	installerID, err := req.resolvePackageID(ctx)
	if err != nil {
		// skipauth: request-shape conflict is a 400 before an authz check is applicable.
		if az, ok := authzctx.FromContext(ctx); ok {
			az.SetChecked()
		}
		return getSoftwareInstallerTokenResponse{Err: err}, nil
	}
	token, err := svc.GenerateSoftwareInstallerToken(ctx, req.Alt, req.TitleID, req.TeamID, installerID)
	if err != nil {
		return getSoftwareInstallerTokenResponse{Err: err}, nil
	}
	return getSoftwareInstallerTokenResponse{Token: token}, nil
}

func getSoftwarePackageEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getSoftwarePackageRequest)
	payload, err := svc.DownloadSoftwareInstaller(ctx, false, req.Alt, req.TitleID, req.TeamID, &req.PackageID)
	if err != nil {
		return orbitDownloadSoftwareInstallerResponse{Err: err}, nil
	}
	return orbitDownloadSoftwareInstallerResponse{payload: payload}, nil
}

func getSoftwarePackageTokenEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getSoftwarePackageRequest)
	token, err := svc.GenerateSoftwareInstallerToken(ctx, req.Alt, req.TitleID, req.TeamID, &req.PackageID)
	if err != nil {
		return getSoftwareInstallerTokenResponse{Err: err}, nil
	}
	return getSoftwareInstallerTokenResponse{Token: token}, nil
}

func downloadSoftwareInstallerEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*downloadSoftwareInstallerRequest)

	meta, err := svc.GetSoftwareInstallerTokenMetadata(ctx, req.Token, req.TitleID)
	if err != nil {
		return orbitDownloadSoftwareInstallerResponse{Err: err}, nil
	}

	// Zero InstallerID means the token was minted without a specific pin — fall
	// back to first-added by passing nil.
	var installerID *uint
	if meta.InstallerID != 0 {
		installerID = &meta.InstallerID
	}
	payload, err := svc.DownloadSoftwareInstaller(ctx, true, "media", meta.TitleID, &meta.TeamID, installerID)
	if err != nil {
		return orbitDownloadSoftwareInstallerResponse{Err: err}, nil
	}

	return orbitDownloadSoftwareInstallerResponse{payload: payload}, nil
}

func (svc *Service) GenerateSoftwareInstallerToken(ctx context.Context, _ string, _ uint, _ *uint, _ *uint) (string, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return "", fleet.ErrMissingLicense
}

func (svc *Service) GetSoftwareInstallerTokenMetadata(ctx context.Context, _ string, _ uint) (*fleet.SoftwareInstallerTokenMetadata,
	error,
) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

func (svc *Service) GetSoftwareInstallerMetadata(ctx context.Context, _ bool, _ uint, _ *uint) (*fleet.SoftwareInstaller, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

type getSoftwareInstallerResponse struct {
	// Package and SoftwareInstaller carry the same installer; SoftwareInstaller is
	// the deprecated alias.
	Package           *fleet.SoftwareInstaller `json:"package,omitempty"`
	SoftwareInstaller *fleet.SoftwareInstaller `json:"software_installer,omitempty"`
	Err               error                    `json:"error,omitempty"`
}

func (r getSoftwareInstallerResponse) Error() error { return r.Err }

type getSoftwareInstallerTokenResponse struct {
	Err   error  `json:"error,omitempty"`
	Token string `json:"token"`
}

func (r getSoftwareInstallerTokenResponse) Error() error { return r.Err }

type orbitDownloadSoftwareInstallerResponse struct {
	Err error `json:"error,omitempty"`
	// fields used by hijackRender for the response.
	payload *fleet.DownloadSoftwareInstallerPayload
}

func (r orbitDownloadSoftwareInstallerResponse) Error() error { return r.Err }

func (r orbitDownloadSoftwareInstallerResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	w.Header().Set("Content-Length", strconv.Itoa(int(r.payload.Size)))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment;filename="%s"`, r.payload.Filename))

	// Lifted here, not in the server's timeout middleware, so it only happens once the
	// request is authorized: error responses are encoded before HijackRender is reached.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
		logging.WithExtras(ctx, "write_deadline_err", err)
	}

	// OK to just log the error here as writing anything on
	// `http.ResponseWriter` sets the status code to 200 (and it can't be
	// changed.) Clients should rely on matching content-length with the
	// header provided
	if n, err := io.Copy(w, r.payload.Installer); err != nil {
		logging.WithExtras(ctx, "err", err, "bytes_copied", n)
	}
	r.payload.Installer.Close()
}

func (svc *Service) DownloadSoftwareInstaller(ctx context.Context, _ bool, _ string, _ uint,
	_ *uint, _ *uint) (*fleet.DownloadSoftwareInstallerPayload,
	error,
) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

/////////////////////////////////////////////////////////////////////////////////
// Request to install software in a host
/////////////////////////////////////////////////////////////////////////////////

type installSoftwareRequest struct {
	HostID          uint `url:"host_id"`
	SoftwareTitleID uint `url:"software_title_id"`
}

type installSoftwareResponse struct {
	Err error `json:"error,omitempty"`
}

func (r installSoftwareResponse) Error() error { return r.Err }

func (r installSoftwareResponse) Status() int { return http.StatusAccepted }

func installSoftwareTitleEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*installSoftwareRequest)

	err := svc.InstallSoftwareTitle(ctx, req.HostID, req.SoftwareTitleID)
	if err != nil {
		return installSoftwareResponse{Err: err}, nil
	}

	return installSoftwareResponse{}, nil
}

func (svc *Service) InstallSoftwareTitle(ctx context.Context, hostID uint, softwareTitleID uint) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

func (svc *Service) CheckCanInstallVPPApps(ctx context.Context, appleDevice bool, host *fleet.Host) error {
	return fleet.ErrMissingLicense // called downstream of auth checks so doesn't need skipauth
}

func (svc *Service) InstallVPPAppPostValidation(ctx context.Context, host *fleet.Host, vppApp *fleet.VPPApp, opts fleet.HostSoftwareInstallOptions) (string, error) {
	return "", fleet.ErrMissingLicense // called downstream of auth checks so doesn't need skipauth
}

func (svc *Service) InstallInHouseAppForSetupExperience(ctx context.Context, host *fleet.Host, inHouseAppID uint, softwareTitleID uint) (string, error) {
	return "", fleet.ErrMissingLicense // called downstream of auth checks so doesn't need skipauth
}

////////////////////////////////////////////////////////////////////////////////
// Uninstall software
////////////////////////////////////////////////////////////////////////////////

type uninstallSoftwareRequest struct {
	HostID          uint `url:"host_id"`
	SoftwareTitleID uint `url:"software_title_id"`
}

func uninstallSoftwareTitleEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*uninstallSoftwareRequest)

	err := svc.UninstallSoftwareTitle(ctx, req.HostID, req.SoftwareTitleID)
	if err != nil {
		return installSoftwareResponse{Err: err}, nil
	}

	return installSoftwareResponse{}, nil
}

func (svc *Service) UninstallSoftwareTitle(ctx context.Context, _ uint, _ uint) error {
	// skipauth: No authorization check needed due to implementation returning only license error.
	svc.authz.SkipAuthorization(ctx)
	return fleet.ErrMissingLicense
}

////////////////////////////////////////////////////////////////////////////////
// Get software uninstall results (host details and self service)
////////////////////////////////////////////////////////////////////////////////

type getSoftwareInstallResultsRequest struct {
	InstallUUID string `url:"install_uuid"`
}

type getDeviceSoftwareInstallResultsRequest struct {
	Token       string `url:"token"`
	InstallUUID string `url:"install_uuid"`
}

func (r *getDeviceSoftwareInstallResultsRequest) deviceAuthToken() string {
	return r.Token
}

type getSoftwareInstallResultsResponse struct {
	Err     error                              `json:"error,omitempty"`
	Results *fleet.HostSoftwareInstallerResult `json:"results,omitempty"`
}

func (r getSoftwareInstallResultsResponse) Error() error { return r.Err }

func getDeviceSoftwareInstallResultsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	_, ok := hostctx.FromContext(ctx)
	if !ok {
		err := ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		return getSoftwareInstallResultsResponse{Err: err}, nil
	}

	req := request.(*getDeviceSoftwareInstallResultsRequest)
	results, err := svc.GetSoftwareInstallResults(ctx, req.InstallUUID)
	if err != nil {
		return getSoftwareInstallResultsResponse{Err: err}, nil
	}

	return &getSoftwareInstallResultsResponse{Results: results}, nil
}

func getSoftwareInstallResultsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getSoftwareInstallResultsRequest)

	results, err := svc.GetSoftwareInstallResults(ctx, req.InstallUUID)
	if err != nil {
		return getSoftwareInstallResultsResponse{Err: err}, nil
	}

	return &getSoftwareInstallResultsResponse{Results: results}, nil
}

func (svc *Service) GetSoftwareInstallResults(ctx context.Context, resultUUID string) (*fleet.HostSoftwareInstallerResult, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

////////////////////////////////////////////////////////////////////////////////
// Get software uninstall results from My device page
////////////////////////////////////////////////////////////////////////////////

type getDeviceSoftwareUninstallResultsRequest struct {
	Token       string `url:"token"`
	ExecutionID string `url:"execution_id"`
}

func (r *getDeviceSoftwareUninstallResultsRequest) deviceAuthToken() string {
	return r.Token
}

func getDeviceSoftwareUninstallResultsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	host, ok := hostctx.FromContext(ctx)
	if !ok {
		err := ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		return getSoftwareInstallResultsResponse{Err: err}, nil
	}

	req := request.(*getDeviceSoftwareUninstallResultsRequest)
	scriptResult, err := svc.GetSelfServiceUninstallScriptResult(ctx, host, req.ExecutionID)
	if err != nil {
		return fleet.GetScriptResultResponse{Err: err}, nil
	}

	return setUpGetScriptResultResponse(scriptResult), nil
}

func (svc *Service) GetSelfServiceUninstallScriptResult(ctx context.Context, host *fleet.Host, execID string) (*fleet.HostScriptResult, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

////////////////////////////////////////////////////////////////////////////////
// Batch replace software installers
////////////////////////////////////////////////////////////////////////////////

type batchSetSoftwareInstallersRequest struct {
	TeamName string                            `json:"-" query:"fleet_name,optional"`
	DryRun   bool                              `json:"-" query:"dry_run,optional"` // if true, apply validation but do not save changes
	Software []*fleet.SoftwareInstallerPayload `json:"software"`
}

type batchSetSoftwareInstallersResponse struct {
	RequestUUID string `json:"request_uuid"`
	Err         error  `json:"error,omitempty"`
}

func (r batchSetSoftwareInstallersResponse) Error() error { return r.Err }
func (r batchSetSoftwareInstallersResponse) Status() int  { return http.StatusAccepted }

func batchSetSoftwareInstallersEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*batchSetSoftwareInstallersRequest)
	requestUUID, err := svc.BatchSetSoftwareInstallers(ctx, req.TeamName, req.Software, req.DryRun)
	if err != nil {
		return batchSetSoftwareInstallersResponse{Err: err}, nil
	}
	return batchSetSoftwareInstallersResponse{RequestUUID: requestUUID}, nil
}

func (svc *Service) BatchSetSoftwareInstallers(ctx context.Context, tmName string, payloads []*fleet.SoftwareInstallerPayload, dryRun bool) (string, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return "", fleet.ErrMissingLicense
}

type batchSetSoftwareInstallersResultRequest struct {
	RequestUUID string `url:"request_uuid"`
	TeamName    string `query:"fleet_name,optional"`
	DryRun      bool   `query:"dry_run,optional"` // if true, apply validation but do not save changes
}

type batchSetSoftwareInstallersResultResponse struct {
	Status   string                          `json:"status"`
	Message  string                          `json:"message"`
	Packages []fleet.SoftwarePackageResponse `json:"packages"`
	// DeletedPackages lists the packages the batch deleted (dry run: would
	// delete) because their title matches no entry in the request payload.
	DeletedPackages []fleet.DeletedSoftwarePackage `json:"deleted_packages,omitempty"`
	// Categories lists the self-service categories the batch's software references.
	Categories []string `json:"categories,omitempty"`
	// DownloadProgress reports each package's download status while the batch runs.
	DownloadProgress []fleet.SoftwarePackageDownloadProgress `json:"download_progress,omitempty"`

	Err error `json:"error,omitempty"`
}

func (r batchSetSoftwareInstallersResultResponse) Error() error { return r.Err }

func batchSetSoftwareInstallersResultEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*batchSetSoftwareInstallersResultRequest)
	result, err := svc.GetBatchSetSoftwareInstallersResult(ctx, req.TeamName, req.RequestUUID, req.DryRun)
	if err != nil {
		return batchSetSoftwareInstallersResultResponse{Err: err}, nil
	}
	return batchSetSoftwareInstallersResultResponse{
		Status:           result.Status,
		Message:          result.Message,
		Packages:         result.Packages,
		DeletedPackages:  result.DeletedPackages,
		Categories:       result.Categories,
		DownloadProgress: result.DownloadProgress,
	}, nil
}

func (svc *Service) GetBatchSetSoftwareInstallersResult(ctx context.Context, tmName string, requestUUID string, dryRun bool) (*fleet.BatchSetSoftwareInstallersResult, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

//////////////////////////////////////////////////////////////////////////////
// Self Service Install
//////////////////////////////////////////////////////////////////////////////

type fleetSelfServiceSoftwareInstallRequest struct {
	Token           string `url:"token"`
	SoftwareTitleID uint   `url:"software_title_id"`
}

func (r *fleetSelfServiceSoftwareInstallRequest) deviceAuthToken() string {
	return r.Token
}

type submitSelfServiceSoftwareInstallResponse struct {
	Err error `json:"error,omitempty"`
}

func (r submitSelfServiceSoftwareInstallResponse) Error() error { return r.Err }
func (r submitSelfServiceSoftwareInstallResponse) Status() int  { return http.StatusAccepted }

func submitSelfServiceSoftwareInstall(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	host, ok := hostctx.FromContext(ctx)
	if !ok {
		err := ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		return submitSelfServiceSoftwareInstallResponse{Err: err}, nil
	}

	req := request.(*fleetSelfServiceSoftwareInstallRequest)
	if err := svc.SelfServiceInstallSoftwareTitle(ctx, host, req.SoftwareTitleID); err != nil {
		return submitSelfServiceSoftwareInstallResponse{Err: err}, nil
	}

	return submitSelfServiceSoftwareInstallResponse{}, nil
}

func (svc *Service) SelfServiceInstallSoftwareTitle(ctx context.Context, host *fleet.Host, softwareTitleID uint) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

type fleetSelfServiceSoftwareInstallAllRequest struct {
	Token      string `url:"token"`
	CategoryID *uint  `query:"category_id,optional"`
	// Query mirrors the `query` param on the self-service list endpoint. When
	// set, only titles whose name, bundle_identifier, or custom display_name
	// matches are queued, so the button installs exactly what the user sees
	// on screen.
	Query string `query:"query,optional"`
}

func (r *fleetSelfServiceSoftwareInstallAllRequest) deviceAuthToken() string {
	return r.Token
}

type submitSelfServiceSoftwareInstallAllResponse struct {
	Err error `json:"error,omitempty"`
}

func (r submitSelfServiceSoftwareInstallAllResponse) Error() error { return r.Err }
func (r submitSelfServiceSoftwareInstallAllResponse) Status() int  { return http.StatusAccepted }

func submitSelfServiceSoftwareInstallAll(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	host, ok := hostctx.FromContext(ctx)
	if !ok {
		err := ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		return submitSelfServiceSoftwareInstallAllResponse{Err: err}, nil
	}

	req := request.(*fleetSelfServiceSoftwareInstallAllRequest)
	if err := svc.SelfServiceInstallAllSoftwareTitles(ctx, host, req.CategoryID, req.Query); err != nil {
		return submitSelfServiceSoftwareInstallAllResponse{Err: err}, nil
	}

	return submitSelfServiceSoftwareInstallAllResponse{}, nil
}

func (svc *Service) SelfServiceInstallAllSoftwareTitles(ctx context.Context, host *fleet.Host, categoryID *uint, matchQuery string) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

type fleetDeviceSoftwareUninstallRequest struct {
	Token           string `url:"token"`
	SoftwareTitleID uint   `url:"software_title_id"`
}

func (r *fleetDeviceSoftwareUninstallRequest) deviceAuthToken() string {
	return r.Token
}

type submitDeviceSoftwareUninstallResponse struct {
	Err error `json:"error,omitempty"`
}

func (r submitDeviceSoftwareUninstallResponse) Error() error { return r.Err }
func (r submitDeviceSoftwareUninstallResponse) Status() int  { return http.StatusAccepted }

func submitDeviceSoftwareUninstall(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	host, ok := hostctx.FromContext(ctx)
	if !ok {
		err := ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		return submitDeviceSoftwareUninstallResponse{Err: err}, nil
	}

	req := request.(*fleetDeviceSoftwareUninstallRequest)
	if err := svc.UninstallSoftwareTitle(ctx, host.ID, req.SoftwareTitleID); err != nil {
		return submitDeviceSoftwareUninstallResponse{Err: err}, nil
	}

	return submitDeviceSoftwareUninstallResponse{}, nil
}

func (svc *Service) HasSelfServiceSoftwareInstallers(ctx context.Context, host *fleet.Host) (bool, error) {
	alreadyAuthenticated := svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) ||
		svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL)
	if !alreadyAuthenticated {
		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return false, err
		}
	}

	return svc.ds.HasSelfServiceSoftwareInstallers(ctx, host.Platform, host.TeamID)
}

//////////////////////////////////////////////////////////////////////////////
// VPP App Store Apps Batch Install
//////////////////////////////////////////////////////////////////////////////

type batchAssociateAppStoreAppsRequest struct {
	TeamName string                  `json:"-" query:"fleet_name,optional"`
	DryRun   bool                    `json:"-" query:"dry_run,optional"`
	Apps     []fleet.VPPBatchPayload `json:"app_store_apps"`
}

func (b *batchAssociateAppStoreAppsRequest) DecodeBody(ctx context.Context, r io.Reader, u url.Values, c []*x509.Certificate) error {
	if err := json.NewDecoder(r).Decode(b); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return ctxerr.Wrap(ctx, fleet.NewUserMessageError(fmt.Errorf("Couldn't edit software. %q must be a %s, found %s", typeErr.Field, typeErr.Type.String(), typeErr.Value), http.StatusBadRequest))
		}
	}

	return nil
}

type batchAssociateAppStoreAppsResponse struct {
	Apps []fleet.VPPAppResponse `json:"app_store_apps"`
	// Categories lists the self-service categories the batch's apps reference.
	Categories []string `json:"categories,omitempty"`
	Err        error    `json:"error,omitempty"`
}

func (r batchAssociateAppStoreAppsResponse) Error() error { return r.Err }

func batchAssociateAppStoreAppsEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*batchAssociateAppStoreAppsRequest)
	apps, categories, err := svc.BatchAssociateVPPApps(ctx, req.TeamName, req.Apps, req.DryRun)
	if err != nil {
		return batchAssociateAppStoreAppsResponse{Err: err}, nil
	}
	return batchAssociateAppStoreAppsResponse{Apps: apps, Categories: categories}, nil
}

func (svc *Service) BatchAssociateVPPApps(ctx context.Context, teamName string, payloads []fleet.VPPBatchPayload, dryRun bool) ([]fleet.VPPAppResponse, []string, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, nil, fleet.ErrMissingLicense
}

type getInHouseAppManifestRequest struct {
	TitleID uint   `url:"title_id"`
	Token   string `url:"token"`
}

type getInHouseAppManifestResponse struct {
	// Manifest field is used in HijackRender for the response.
	Manifest []byte

	Err error `json:"error,omitempty"`
}

func (r getInHouseAppManifestResponse) Error() error { return r.Err }

func (r getInHouseAppManifestResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	// make the browser download the content to a file
	w.Header().Add("Content-Disposition", `attachment; filename="in-house-app-manifest.plist"`)
	// explicitly set the content length before the write, so the caller can
	// detect short writes (if it fails to send the full content properly)
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(r.Manifest)), 10))
	// this content type will make macos open the profile with the proper application
	w.Header().Set("Content-Type", "application/x-apple-aspen-config; charset=utf-8")
	// prevent detection of content, obey the provided content-type
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if n, err := w.Write(r.Manifest); err != nil {
		logging.WithExtras(ctx, "err", err, "written", n)
	}
}

func getInHouseAppManifestEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getInHouseAppManifestRequest)
	manifest, err := svc.GetInHouseAppManifest(ctx, req.TitleID, req.Token)
	if err != nil {
		return &getInHouseAppManifestResponse{Err: err}, nil
	}

	return &getInHouseAppManifestResponse{Manifest: manifest}, nil
}

func (svc *Service) GetInHouseAppManifest(ctx context.Context, titleID uint, token string) ([]byte, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

type getInHouseAppPackageRequest struct {
	TitleID uint   `url:"title_id"`
	Token   string `url:"token"`
}

type getInHouseAppPackageResponse struct {
	payload *fleet.DownloadSoftwareInstallerPayload

	Err error `json:"error,omitempty"`
}

func (r getInHouseAppPackageResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	w.Header().Set("Content-Length", strconv.Itoa(int(r.payload.Size)))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment;filename="%s"`, r.payload.Filename))

	// OK to just log the error here as writing anything on
	// `http.ResponseWriter` sets the status code to 200 (and it can't be
	// changed.) Clients should rely on matching content-length with the
	// header provided
	if n, err := io.Copy(w, r.payload.Installer); err != nil {
		logging.WithExtras(ctx, "err", err, "bytes_copied", n)
	}
	r.payload.Installer.Close()
}

func (r getInHouseAppPackageResponse) Error() error { return r.Err }

func getInHouseAppPackageEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getInHouseAppPackageRequest)
	file, err := svc.GetInHouseAppPackage(ctx, req.TitleID, req.Token)
	if err != nil {
		return &getInHouseAppPackageResponse{Err: err}, nil
	}

	return &getInHouseAppPackageResponse{payload: file}, nil
}

func (svc *Service) GetInHouseAppPackage(ctx context.Context, titleID uint, token string) (*fleet.DownloadSoftwareInstallerPayload, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}
