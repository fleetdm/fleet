package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"

	authzctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	mdmlifecycle "github.com/fleetdm/fleet/v4/server/mdm/lifecycle"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/reconcile"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/worker"
	"github.com/gocarina/gocsv"
	"github.com/google/uuid"
)

func hostDetailResponseForHost(ctx context.Context, svc fleet.Service, host *fleet.HostDetail) (*fleet.HostDetailResponse, error) {
	var isADEEnrolledIDevice bool
	if fleet.IsAppleMobilePlatform(host.Platform) {
		ac, err := svc.AppConfigObfuscated(ctx)
		if err != nil {
			return nil, err
		}
		if ac.MDM.EnabledAndConfigured && license.IsPremium(ctx) {
			hdep, err := svc.GetHostDEPAssignment(ctx, &host.Host)
			if err != nil && !fleet.IsNotFound(err) {
				return nil, err
			}
			if hdep != nil {
				isADEEnrolledIDevice = hdep.IsDEPAssignedToFleet()
			}
		}
	}

	// For ADE-enrolled iDevices, we get a more precise location via the MDM protocol if in lost mode and location is queried
	// and store it in Fleet, if not found use the known public ip
	geoLoc := svc.LookupGeoIP(ctx, host.PublicIP)
	if isADEEnrolledIDevice && (host.MDM.DeviceStatus == nil || *host.MDM.DeviceStatus == string(fleet.DeviceStatusLocked)) {
		var err error
		hostLocationData, err := svc.GetHostLocationData(ctx, host.ID)
		if err != nil && !fleet.IsNotFound(err) {
			return nil, err
		}

		if hostLocationData != nil {
			geoLoc = hostLocationData
		}
	}

	return &fleet.HostDetailResponse{
		HostDetail:            *host,
		Status:                host.Status(time.Now()),
		DisplayText:           host.Hostname,
		DisplayName:           host.DisplayName(),
		Geolocation:           geoLoc,
		HardwareMarketingName: host.HardwareMarketingName(),
	}, nil
}

func (svc *Service) GetHostLocationData(ctx context.Context, hostID uint) (*fleet.GeoLocation, error) {
	var ret fleet.GeoLocation

	locData, err := svc.ds.GetHostLocationData(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host location data")
	}

	ret.Geometry = &fleet.Geometry{
		Type:        fleet.PointGeometryType,
		Coordinates: []float64{locData.Latitude, locData.Longitude},
	}

	ret.Source = fleet.DeviceLocationSource

	return &ret, nil
}

////////////////////////////////////////////////////////////////////////////////
// List Hosts
////////////////////////////////////////////////////////////////////////////////

type listHostsRequest struct {
	Opts fleet.HostListOptions `url:"host_options"`
}

type listHostsResponse struct {
	Hosts []fleet.HostResponse `json:"hosts"`
	// Software is populated with the software version corresponding to the
	// software_version_id (or software_id) filter if one is provided with the
	// request (and it exists in the database). It is nil otherwise and absent of
	// the JSON response payload.
	Software *fleet.Software `json:"software,omitempty"`
	// SoftwareTitle is populated with the title corresponding to the
	// software_title_id filter if one is provided with the request (and it
	// exists in the database). It is nil otherwise and absent of the JSON
	// response payload.
	SoftwareTitle *fleet.SoftwareTitle `json:"software_title,omitempty"`
	// MDMSolution is populated with the MDM solution corresponding to the mdm_id
	// filter if one is provided with the request (and it exists in the
	// database). It is nil otherwise and absent of the JSON response payload.
	MDMSolution *fleet.MDMSolution `json:"mobile_device_management_solution,omitempty"`
	// MunkiIssue is populated with the munki issue corresponding to the
	// munki_issue_id filter if one is provided with the request (and it exists
	// in the database). It is nil otherwise and absent of the JSON response
	// payload.
	MunkiIssue *fleet.MunkiIssue `json:"munki_issue,omitempty"`

	Err error `json:"error,omitempty"`
}

func (r listHostsResponse) Error() error { return r.Err }

type streamHostsResponse struct {
	listHostsResponse
	// HostResponseIterator is an iterator to stream hosts one by one.
	HostResponseIterator iter.Seq2[*fleet.HostResponse, error] `json:"-"`
	// MarshalJSON is an optional custom JSON marshaller for the response,
	// used for testing purposes only.
	MarshalJSON func(v any) ([]byte, error) `json:"-"`
}

func (r streamHostsResponse) Error() error { return r.Err }

func (r streamHostsResponse) HijackRender(_ context.Context, w http.ResponseWriter) {
	aliasRules := endpointer.ExtractAliasRules(listHostsResponse{})
	w.Header().Set("Content-Type", "application/json")
	// If no iterator is provided, return a 500.
	if r.HostResponseIterator == nil {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error": "no host iterator provided"}`)
		return
	}

	// From here on we're committing to a "successful" response,
	// where the client will have to look for an `error` key
	// in the JSON to determine actual status.
	w.WriteHeader(http.StatusOK)

	// Create a no-op flush function in case the ResponseWriter doesn't implement http.Flusher.
	flush := func() {}
	if f, ok := w.(http.Flusher); ok {
		flush = f.Flush
	}

	// Use the default json marshaller unless a custom one is provided (for testing).
	marshalJson := json.Marshal
	if r.MarshalJSON != nil {
		marshalJson = r.MarshalJSON
	}

	// Create function for returning errors in the JSON response.
	marshalError := func(errString string) string {
		errData, err := json.Marshal(map[string]string{"error": errString})
		if err != nil {
			return `{"error": "unknown error"}`
		}
		return string(errData[1 : len(errData)-1])
	}

	// Start the JSON object.
	fmt.Fprint(w, `{`)
	firstKey := true

	t := reflect.TypeFor[listHostsResponse]()
	v := reflect.ValueOf(r.listHostsResponse)

	// The set of properties of listHostsResponse to consider for output.
	fieldNames := []string{"Software", "SoftwareTitle", "MDMSolution", "MunkiIssue"}

	// Iterate over the non-host keys in the response and write them if they are non-nil.
	for i, fieldName := range fieldNames {
		// Get the JSON tag name for the field.
		fieldDef, _ := t.FieldByName(fieldName)
		tag := fieldDef.Tag.Get("json")
		parts := strings.Split(tag, ",")
		name := parts[0]

		// Get the actual value for the field.
		fieldValue := v.FieldByName(fieldName)
		if !fieldValue.IsValid() {
			// Panic if the field is not found.
			// This indicates a programming error (we put something bad in the keys list).
			panic(fmt.Sprintf("field %s not found in listHostsResponse", fieldName))
		}
		if !fieldValue.IsNil() {
			if i > 0 && !firstKey {
				fmt.Fprint(w, `,`)
			}
			data, err := marshalJson(fieldValue.Interface())
			if err != nil {
				// On error, write the error key and return.
				// Marshal the error as a JSON object without the surrounding braces,
				// in case the error string itself contains characters that would break
				// the JSON response.
				fmt.Fprint(w, marshalError(fmt.Sprintf("marshaling %s: %s", name, err.Error())))
				fmt.Fprint(w, `}`)
				return
			}
			// Output the key and value.
			fmt.Fprintf(w, `"%s":`, name)
			fmt.Fprint(w, string(data))
			flush()
			firstKey = false
		}
	}

	if !firstKey {
		fmt.Fprint(w, `,`)
	}

	// Start the hosts array.
	fmt.Fprint(w, `"hosts": [`)
	firstHost := true
	// Get hosts one at a time from the iterator and write them out.
	for hostResp, err := range r.HostResponseIterator {
		if err != nil {
			fmt.Fprint(w, `],`)
			fmt.Fprint(w, marshalError(fmt.Sprintf("getting host %s: ", err.Error())))
			fmt.Fprint(w, `}`)
			return
		}
		data, err := marshalJson(hostResp)
		if err != nil {
			fmt.Fprint(w, `],`)
			fmt.Fprint(w, marshalError(fmt.Sprintf("marshaling host response: %s", err.Error())))
			fmt.Fprint(w, `}`)
			return
		}
		data = endpointer.DuplicateJSONKeys(data, aliasRules, endpointer.DuplicateJSONKeysOpts{Compact: true})
		if !firstHost {
			fmt.Fprint(w, `,`)
		}
		fmt.Fprint(w, string(data))
		flush()
		firstHost = false
	}
	// Close the hosts array and the JSON object.
	fmt.Fprint(w, `]}`)
}

func listHostsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*listHostsRequest)

	var software *fleet.Software
	if req.Opts.SoftwareVersionIDFilter != nil {
		var err error

		id := req.Opts.SoftwareVersionIDFilter

		sw, err := svc.SoftwareByID(ctx, *id, req.Opts.TeamFilter, false)
		switch {
		case err == nil:
			software = sw

		case fleet.IsNotFound(err):
			// Look for lite summary data as admin
			systemCtx := viewer.NewSystemContext(ctx)
			swLite, errLite := svc.SoftwareLiteByID(systemCtx, *id)
			if errLite != nil && !fleet.IsNotFound(errLite) {
				return listHostsResponse{Err: errLite}, nil
			}
			if errLite == nil {
				software = &fleet.Software{
					ID:      *id,
					Name:    swLite.Name,
					Version: swLite.Version,
				}
			}
		default:
			return listHostsResponse{Err: err}, nil
		}
	}

	var softwareTitle *fleet.SoftwareTitle
	if req.Opts.SoftwareTitleIDFilter != nil {
		titleID := *req.Opts.SoftwareTitleIDFilter

		// 1. Try full title for this team.
		// Needed in order to grab display_name if it exists.
		st, err := svc.SoftwareTitleByID(ctx, titleID, req.Opts.TeamFilter)
		switch {
		case err == nil:
			softwareTitle = st

		case fleet.IsNotFound(err):
			// SoftwareTitleByID depends on the software_titles_host_counts
			// aggregate, populated only by the periodic
			// SyncHostsSoftwareTitles job, so a title just installed on an
			// in-scope host can be NotFound here until the next sync. Fall
			// back to a live join instead of leaving softwareTitle unset.
			name, displayName, errName := svc.SoftwareTitleNameForHostFilter(ctx, titleID, req.Opts.TeamFilter)
			if errName != nil && !fleet.IsNotFound(errName) {
				return listHostsResponse{Err: errName}, nil
			}
			if errName == nil {
				softwareTitle = &fleet.SoftwareTitle{
					ID: titleID,
				}
				if displayName != "" {
					softwareTitle.DisplayName = displayName
				} else {
					softwareTitle.Name = name
				}
			}
		default:
			return listHostsResponse{Err: err}, nil
		}
	}

	var mdmSolution *fleet.MDMSolution
	if req.Opts.MDMIDFilter != nil {
		var err error
		mdmSolution, err = svc.GetMDMSolution(ctx, *req.Opts.MDMIDFilter)
		if err != nil && !fleet.IsNotFound(err) { // ignore not found, just return nil for the MDM solution in that case
			return listHostsResponse{Err: err}, nil
		}
	}

	var munkiIssue *fleet.MunkiIssue
	if req.Opts.MunkiIssueIDFilter != nil {
		var err error
		munkiIssue, err = svc.GetMunkiIssue(ctx, *req.Opts.MunkiIssueIDFilter)
		if err != nil && !fleet.IsNotFound(err) { // ignore not found, just return nil for the munki issue in that case
			return listHostsResponse{Err: err}, nil
		}
	}

	// Get an iterator to stream hosts one by one.
	hostIterator, err := svc.StreamHosts(ctx, req.Opts)
	if err != nil {
		return listHostsResponse{Err: err}, nil
	}

	// The `hostIterator` only yields `fleet.Host` instances, which doesn't include
	// labels or other fields included in `fleet.HostResponse`, so we create another
	// iterator to act as a transformer from `fleet.Host` to `fleet.HostResponse`.
	hostResponseIterator := func() iter.Seq2[*fleet.HostResponse, error] {
		return func(yield func(*fleet.HostResponse, error) bool) {
			for host, err := range hostIterator {
				if err != nil {
					yield(nil, err)
					return
				}
				h := fleet.HostResponseForHost(ctx, svc, host)
				if req.Opts.PopulateLabels {
					labels, err := svc.ListLabelsForHost(ctx, h.ID)
					if err != nil {
						yield(nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("failed to list labels for host %d", h.ID)))
						return
					}
					h.Labels = labels
				}
				if !yield(h, nil) {
					return // consumer wants us to stop
				}
			}
		}
	}

	return streamHostsResponse{
		listHostsResponse: listHostsResponse{
			Software:      software,
			SoftwareTitle: softwareTitle,
			MDMSolution:   mdmSolution,
			MunkiIssue:    munkiIssue,
		},
		HostResponseIterator: hostResponseIterator(),
	}, nil
}

func (svc *Service) GetMDMSolution(ctx context.Context, mdmID uint) (*fleet.MDMSolution, error) {
	// require list hosts permission to view this information
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}
	return svc.ds.GetMDMSolution(ctx, mdmID)
}

func (svc *Service) GetMunkiIssue(ctx context.Context, munkiIssueID uint) (*fleet.MunkiIssue, error) {
	// require list hosts permission to view this information
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}
	return svc.ds.GetMunkiIssue(ctx, munkiIssueID)
}

func (svc *Service) ListHosts(ctx context.Context, opt fleet.HostListOptions) ([]*fleet.Host, error) {
	hostIterator, err := svc.StreamHosts(ctx, opt)
	if err != nil {
		return nil, err
	}
	var hosts []*fleet.Host
	for host, err := range hostIterator {
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, nil
}

// sanitizeNonPremiumHostListOptions clears filter fields that are only valid
// on a Fleet Premium license so that free-tier callers see unfiltered results.
func sanitizeNonPremiumHostListOptions(isPremium bool, opt *fleet.HostListOptions) {
	if isPremium {
		return
	}
	opt.LowDiskSpaceFilter = nil
	opt.MDMBootstrapPackageFilter = nil
	opt.PopulateSoftwareVulnerabilityDetails = false
	opt.DEPProfileErrorFilter = nil
	opt.DEPAssignProfileResponseFilter = nil
}

// suppressAndroidBYODWipeStatus reports the transient wipe status for Android BYOD (personal) hosts as a pending
// unenroll. Unenrolling such a host fires a work-profile-only AMAPI WIPE under the hood (see UnenrollAndroidHost), which
// writes wipe_ref and would otherwise surface as a pending wipe. The admin clicked Unenroll, not Wipe, but the UI still
// needs to know something is pending so it can hide the actions that conflict with it.
func suppressAndroidBYODWipeStatus(host *fleet.Host) {
	if host.FleetPlatform() == "android" &&
		host.MDM.EnrollmentStatus != nil && fleet.IsPersonalEnrollmentStatus(*host.MDM.EnrollmentStatus) &&
		host.MDM.PendingAction != nil && *host.MDM.PendingAction == string(fleet.PendingActionWipe) {
		host.MDM.DeviceStatus = new(string(fleet.DeviceStatusUnlocked))
		host.MDM.PendingAction = new(string(fleet.PendingActionUnenroll))
	}
}

func (svc *Service) StreamHosts(ctx context.Context, opt fleet.HostListOptions) (iter.Seq2[*fleet.Host, error], error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, fleet.ErrNoContext
	}
	filter := fleet.TeamFilter{User: vc.User, IncludeObserver: true}

	premiumLicense := license.IsPremium(ctx)
	sanitizeNonPremiumHostListOptions(premiumLicense, &opt)

	hosts, err := svc.ds.ListHosts(ctx, filter, opt)
	if err != nil {
		return nil, err
	}

	statusMap := map[uint]*fleet.HostLockWipeStatus{}
	if opt.IncludeDeviceStatus {
		// We query the MDM lock/wipe status for all hosts in a batch to optimize performance.
		statusMap, err = svc.ds.GetHostsLockWipeStatusBatch(ctx, hosts)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get hosts lock/wipe status batch")
		}
	}

	// Create an iterator to return one host at a time, hydrated with extra details as needed.
	hostIterator := func() iter.Seq2[*fleet.Host, error] {
		return func(yield func(*fleet.Host, error) bool) {
			for _, pageHost := range hosts {
				// Hydrate software on a copy instead of slice elements
				// to allow memory to be freed at the end of each iteration ...
				hostCopy := *pageHost
				host := &hostCopy

				if !opt.DisableIssues && !premiumLicense {
					host.HostIssues.CriticalVulnerabilitiesCount = nil
				} else if opt.DisableIssues && premiumLicense {
					var zero uint64
					host.HostIssues.CriticalVulnerabilitiesCount = &zero
				}

				if opt.PopulateSoftware {
					if err = svc.ds.LoadHostSoftware(ctx, host, opt.PopulateSoftwareVulnerabilityDetails); err != nil {
						yield(nil, ctxerr.Wrapf(ctx, err, "get software vulnerability details for host %d", host.ID))
						return
					}
					if !premiumLicense {
						omitHostSoftwareAITool(host.HostSoftware.Software)
					}
				}

				if opt.PopulatePolicies {
					hp, err := svc.ds.ListPoliciesForHost(ctx, host)
					if err != nil {
						yield(nil, ctxerr.Wrapf(ctx, err, "get policies for host %d", host.ID))
						return
					}
					host.Policies = &hp
				}

				if opt.PopulateUsers {
					hu, err := svc.ds.ListHostUsers(ctx, host.ID)
					if err != nil {
						yield(nil, ctxerr.Wrapf(ctx, err, "get users for host %d", host.ID))
						return
					}
					host.Users = hu
				}

				if opt.PopulateEndUsers {
					heu, err := fleet.GetEndUsers(ctx, svc.ds, host.ID)
					if err != nil {
						yield(nil, ctxerr.Wrapf(ctx, err, "get end users for host %d", host.ID))
						return
					}
					host.EndUsers = heu
				}

				if opt.IncludeDeviceStatus {
					if status, ok := statusMap[host.ID]; ok {
						host.MDM.DeviceStatus = ptr.String(string(status.DeviceStatus()))
						host.MDM.PendingAction = ptr.String(string(status.PendingAction()))
					} else {
						// Host has no MDM actions, set defaults
						host.MDM.DeviceStatus = ptr.String(string(fleet.DeviceStatusUnlocked))
						host.MDM.PendingAction = ptr.String(string(fleet.PendingActionNone))
					}
					suppressAndroidBYODWipeStatus(host)
				}

				if !yield(host, nil) {
					return // consumer wants us to stop
				}
			}
		}
	}

	return hostIterator(), nil
}

/////////////////////////////////////////////////////////////////////////////////
// Delete Hosts
/////////////////////////////////////////////////////////////////////////////////

// These values are modified during testing.
var (
	deleteHostsTimeout           = 30 * time.Second
	deleteHostsSkipAuthorization = false
)

type deleteHostsRequest struct {
	IDs []uint `json:"ids"`
	// Using a pointer to help determine whether an empty filter was passed, like: "filters":{}
	Filters *map[string]interface{} `json:"filters"`
}

type deleteHostsResponse struct {
	Err        error `json:"error,omitempty"`
	StatusCode int   `json:"-"`
}

func (r deleteHostsResponse) Error() error { return r.Err }

// Status implements statuser interface to send out custom HTTP success codes.
func (r deleteHostsResponse) Status() int { return r.StatusCode }

func deleteHostsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*deleteHostsRequest)

	// Since bulk deletes can take a long time, after DeleteHostsTimeout, we will return a 202 (Accepted) status code
	// and allow the delete operation to proceed.
	var err error
	deleteDone := make(chan bool, 1)
	ctx = context.WithoutCancel(ctx) // to make sure DB operations don't get killed after we return a 202
	go func() {
		err = svc.DeleteHosts(ctx, req.IDs, req.Filters)
		if err != nil {
			// logging the error for future debug in case we already sent http.StatusAccepted
			logging.WithErr(ctx, err)
		}
		deleteDone <- true
	}()
	select {
	case <-deleteDone:
		if err != nil {
			return deleteHostsResponse{Err: err}, nil
		}
		return deleteHostsResponse{StatusCode: http.StatusOK}, nil
	case <-time.After(deleteHostsTimeout):
		if deleteHostsSkipAuthorization {
			// Only called during testing.
			svc.(validationMiddleware).Service.(*Service).authz.SkipAuthorization(ctx)
		}
		return deleteHostsResponse{StatusCode: http.StatusAccepted}, nil
	}
}

func (svc *Service) DeleteHosts(ctx context.Context, ids []uint, filter *map[string]interface{}) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsListError(ctx, fleet.GitOpsDeleteHostErrorMessage, err)
	}

	opts, lid, err := hostListOptionsFromFilters(filter)
	if err != nil {
		return err
	}

	if len(ids) == 0 && lid == nil && opts == nil {
		return &fleet.BadRequestError{Message: "list of ids or filters must be specified"}
	}

	if len(ids) > 0 && (lid != nil || (opts != nil && !opts.Empty())) {
		return &fleet.BadRequestError{Message: "Cannot specify a list of ids and filters at the same time"}
	}

	doDelete := func(hostIDs []uint, hosts []*fleet.Host) error {
		// Settle Apple Business assignments before anything is written, so the
		// activities below can never claim a deletion the restore path undoes.
		checks, err := svc.checkDEPAssignmentsForDelete(ctx, hosts)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "checking dep assignments before bulk delete")
		}

		// Hosts Apple couldn't be asked about are left in place and reported; the
		// rest of the batch still goes through.
		skipped := make(map[uint]struct{})
		var skippedNames []string
		for _, host := range hosts {
			if checks[host.ID].check == depDeleteUnverified {
				skipped[host.ID] = struct{}{}
				// A host ingested from Apple Business has no display name until it
				// checks in, so fall back to the serial — which is how the admin
				// would look it up in Apple Business anyway.
				name := host.DisplayName()
				if name == "" {
					name = host.HardwareSerial
				}
				skippedNames = append(skippedNames, name)
			}
		}
		if len(skipped) > 0 {
			keptIDs := make([]uint, 0, len(hostIDs))
			for _, id := range hostIDs {
				if _, ok := skipped[id]; !ok {
					keptIDs = append(keptIDs, id)
				}
			}
			keptHosts := make([]*fleet.Host, 0, len(hosts))
			for _, host := range hosts {
				if _, ok := skipped[host.ID]; !ok {
					keptHosts = append(keptHosts, host)
				}
			}
			hostIDs, hosts = keptIDs, keptHosts
		}

		if err := svc.clearDisownedDEPAssignments(ctx, checks); err != nil {
			return err
		}

		if len(hostIDs) == 0 {
			return ctxerr.Wrap(ctx, unverifiedABMHostsError(skippedNames, 0), "deleting hosts")
		}

		if err := svc.ds.DeleteHosts(ctx, hostIDs); err != nil {
			return err
		}

		if err := svc.activitySvc.CleanupHostActivities(ctx, hostIDs); err != nil {
			// Log and continue; hosts are already deleted, so aborting would be worse
			// than leaving orphaned activity_host_past rows.
			err = ctxerr.Wrap(ctx, err, "cleanup host activities after bulk delete")
			svc.logger.ErrorContext(ctx, "failed to cleanup host activities", "err", err)
			ctxerr.Handle(ctx, err)
		}

		mdmLifecycle := mdmlifecycle.New(svc.ds, svc.logger, svc.NewActivity)
		lifecycleErrs := []error{}
		serialsWithErrs := []string{}
		for _, host := range hosts {
			if fleet.ClassicMDMSupported(host.Platform) {
				if err := mdmLifecycle.Do(ctx, mdmlifecycle.HostOptions{
					Action:   mdmlifecycle.HostActionDelete,
					Host:     host,
					Platform: host.Platform,
				}); err != nil {
					lifecycleErrs = append(lifecycleErrs, err)
					serialsWithErrs = append(serialsWithErrs, host.HardwareSerial)
				}
			}
		}
		if len(lifecycleErrs) > 0 {
			msg := fmt.Sprintf("failed to recreate pending host records for one or more MDM devices: %+v", serialsWithErrs)
			return ctxerr.Wrap(ctx, errors.Join(lifecycleErrs...), msg)
		}

		// Create activities for host deletions
		adminUser := authz.UserFromContext(ctx)
		for _, host := range hosts {
			if err := svc.NewActivity(
				ctx,
				adminUser,
				fleet.ActivityTypeDeletedHost{
					HostID:          host.ID,
					HostDisplayName: host.DisplayName(),
					HostSerial:      host.HardwareSerial,
					TriggeredBy:     fleet.DeletedHostTriggeredByManual,
				},
			); err != nil {
				return err
			}
		}

		if len(skippedNames) > 0 {
			return ctxerr.Wrap(ctx, unverifiedABMHostsError(skippedNames, len(hostIDs)), "deleting hosts")
		}

		return nil
	}

	if len(ids) > 0 {
		if err := svc.checkDeleteForHostIDs(ctx, ids); err != nil {
			return err
		}

		hosts, err := svc.ds.ListHostsLiteByIDs(ctx, ids)
		if err != nil {
			return err
		}

		return doDelete(ids, hosts)
	}

	if opts == nil {
		opts = &fleet.HostListOptions{}
	}
	opts.DisableIssues = true // don't check policies for hosts that are about to be deleted
	hostIDs, _, hosts, err := svc.hostIDsAndNamesFromFilters(ctx, *opts, lid)
	if err != nil {
		return err
	}

	if len(hostIDs) == 0 {
		return nil
	}

	err = svc.checkDeleteForHostIDs(ctx, hostIDs)
	if err != nil {
		return err
	}

	return doDelete(hostIDs, hosts)
}

/////////////////////////////////////////////////////////////////////////////////
// Count
/////////////////////////////////////////////////////////////////////////////////

type countHostsRequest struct {
	Opts    fleet.HostListOptions `url:"host_options"`
	LabelID *uint                 `query:"label_id,optional"`
}

type countHostsResponse struct {
	Count int   `json:"count"`
	Err   error `json:"error,omitempty"`
}

func (r countHostsResponse) Error() error { return r.Err }

func countHostsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*countHostsRequest)
	count, err := svc.CountHosts(ctx, req.LabelID, req.Opts)
	if err != nil {
		return countHostsResponse{Err: err}, nil
	}
	return countHostsResponse{Count: count}, nil
}

func (svc *Service) CountHosts(ctx context.Context, labelID *uint, opts fleet.HostListOptions) (int, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return 0, err
	}

	return svc.countHostFromFilters(ctx, labelID, opts)
}

func (svc *Service) countHostFromFilters(ctx context.Context, labelID *uint, opt fleet.HostListOptions) (int, error) {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return 0, fleet.ErrNoContext
	}
	filter := fleet.TeamFilter{User: vc.User, IncludeObserver: true}

	sanitizeNonPremiumHostListOptions(license.IsPremium(ctx), &opt)

	var count int
	var err error
	if labelID != nil {
		count, err = svc.ds.CountHostsInLabel(ctx, filter, *labelID, opt)
	} else {
		count, err = svc.ds.CountHosts(ctx, filter, opt)
	}
	if err != nil {
		return 0, err
	}

	return count, nil
}

/////////////////////////////////////////////////////////////////////////////////
// Search
/////////////////////////////////////////////////////////////////////////////////

type searchHostsRequest struct {
	// MatchQuery is the query SQL
	MatchQuery string `json:"query"`
	// QueryID is the ID of a saved query to run (used to determine if this is a
	// query that observers can run).
	QueryID *uint `json:"report_id" removedkey:"query_id"`
	// ExcludedHostIDs is the list of IDs selected on the caller side
	// (e.g. the UI) that will be excluded from the returned payload.
	ExcludedHostIDs []uint `json:"excluded_host_ids"`
	// ExcludeMobileHosts omits iOS, iPadOS, and Android hosts, which can't be
	// targeted by live reports.
	ExcludeMobileHosts bool `json:"exclude_mobile_hosts"`
}

type searchHostsResponse struct {
	Hosts      []*fleet.HostResponse `json:"hosts"`
	TotalHosts int                   `json:"total_hosts"`
	Err        error                 `json:"error,omitempty"`
}

func (r searchHostsResponse) Error() error { return r.Err }

func searchHostsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*searchHostsRequest)

	hosts, err := svc.SearchHosts(ctx, req.MatchQuery, req.QueryID, req.ExcludedHostIDs, req.ExcludeMobileHosts)
	if err != nil {
		return searchHostsResponse{Err: err}, nil
	}
	totalHosts, err := svc.CountSearchHosts(ctx, req.MatchQuery, req.QueryID, req.ExcludedHostIDs, req.ExcludeMobileHosts)
	if err != nil {
		return searchHostsResponse{Err: err}, nil
	}

	results := []*fleet.HostResponse{}

	for _, h := range hosts {
		results = append(results, fleet.HostResponseForHostCheap(h))
	}

	return searchHostsResponse{
		Hosts:      results,
		TotalHosts: totalHosts,
	}, nil
}

func (svc *Service) SearchHosts(ctx context.Context, matchQuery string, queryID *uint, excludedHostIDs []uint, excludeMobileHosts bool) ([]*fleet.Host, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, fleet.ErrNoContext
	}

	filter := fleet.TeamFilter{User: vc.User}
	if queryID != nil {
		query, err := svc.ds.Query(ctx, *queryID)
		if err != nil {
			return nil, err
		}
		filter.IncludeObserver = query.ObserverCanRun
		// Scope observer access to the query's own team. A user who is observer on
		// multiple teams may only search hosts from the team the query belongs to.
		filter.ObserverTeamID = query.TeamID
	}

	results := []*fleet.Host{}

	hosts, err := svc.ds.SearchHosts(ctx, filter, matchQuery, excludeMobileHosts, excludedHostIDs...)
	if err != nil {
		return nil, err
	}

	results = append(results, hosts...)

	return results, nil
}

func (svc *Service) CountSearchHosts(ctx context.Context, matchQuery string, queryID *uint, excludedHostIDs []uint, excludeMobileHosts bool) (int, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return 0, err
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return 0, fleet.ErrNoContext
	}

	filter := fleet.TeamFilter{User: vc.User}
	if queryID != nil {
		query, err := svc.ds.Query(ctx, *queryID)
		if err != nil {
			return 0, err
		}
		filter.IncludeObserver = query.ObserverCanRun
		filter.ObserverTeamID = query.TeamID
	}

	return svc.ds.CountSearchHosts(ctx, filter, matchQuery, excludeMobileHosts, excludedHostIDs...)
}

/////////////////////////////////////////////////////////////////////////////////
// Get host
/////////////////////////////////////////////////////////////////////////////////

type getHostRequest struct {
	Identifier      string `url:"id"`
	ExcludeSoftware bool   `query:"exclude_software,optional"`
}

type getHostResponse struct {
	Host *fleet.HostDetailResponse `json:"host"`
	Err  error                     `json:"error,omitempty"`
}

func (r getHostResponse) Error() error { return r.Err }

func getHostEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostRequest)
	opts := fleet.HostDetailOptions{
		IncludeCVEScores: false,
		IncludePolicies:  true, // intentionally true to preserve existing behavior,
		ExcludeSoftware:  req.ExcludeSoftware,
	}
	host, err := svc.GetHostByIDOrIdentifier(ctx, req.Identifier, opts)
	if err != nil {
		return getHostResponse{Err: err}, nil
	}

	resp, err := hostDetailResponseForHost(ctx, svc, host)
	if err != nil {
		return getHostResponse{Err: err}, nil
	}

	return getHostResponse{Host: resp}, nil
}

func (svc *Service) GetHost(ctx context.Context, id uint, opts fleet.HostDetailOptions) (*fleet.HostDetail, error) {
	alreadyAuthd := svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) ||
		svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL)
	if !alreadyAuthd {
		// First ensure the user has access to list hosts, then check the specific
		// host once team_id is loaded.
		if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
			return nil, err
		}
	}

	// recalculate host failing_policies_count & total_issues_count, at most every minute
	lastUpdated, err := svc.ds.GetHostIssuesLastUpdated(ctx, id)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "checking host's host_issues last updated:")
	}
	if time.Since(lastUpdated) > time.Minute {
		if err := svc.ds.UpdateHostIssuesFailingPoliciesForSingleHost(ctx, id); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "recalculate host failing policies count:")
		}
	}

	host, err := svc.ds.Host(ctx, id)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host")
	}
	if !opts.IncludeCriticalVulnerabilitiesCount {
		host.HostIssues.CriticalVulnerabilitiesCount = nil
	}

	if !alreadyAuthd {
		// Authorize again with team loaded now that we have team_id
		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return nil, authz.GitOpsFleetError(ctx, host.TeamID, fleet.GitOpsViewHostByIdentifierErrorMessage, err)
		}
	}

	hostDetails, err := svc.getHostDetails(ctx, host, opts)
	if err != nil {
		return nil, err
	}

	return hostDetails, nil
}

func (svc *Service) checkDeleteForHostIDs(ctx context.Context, ids []uint) error {
	for _, id := range ids {
		host, err := svc.ds.HostLite(ctx, id)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host for delete")
		}

		notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(id), "get host for delete")
		if err := svc.authz.AuthorizeOrNotFound(ctx, host, fleet.ActionDeleteHost, notFoundErr); err != nil {
			return authz.GitOpsFleetError(ctx, host.TeamID, fleet.GitOpsDeleteHostErrorMessage, err)
		}
		if err := checkTechnicianDeleteLicense(ctx, host); err != nil {
			return err
		}
	}
	return nil
}

// Technician is a Premium-only role, but sessions and API tokens issued before a
// downgrade to Free keep working.
func checkTechnicianDeleteLicense(ctx context.Context, host *fleet.Host) error {
	if license.IsPremium(ctx) {
		return nil
	}
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil
	}
	isTechnician := vc.User.GlobalRole != nil && *vc.User.GlobalRole == fleet.RoleTechnician
	if host.TeamID != nil {
		isTechnician = isTechnician || vc.User.TeamMembership(func(t fleet.UserTeam) bool {
			return t.Role == fleet.RoleTechnician
		})[*host.TeamID]
	}
	if isTechnician {
		return fleet.ErrMissingLicense
	}
	return nil
}

// //////////////////////////////////////////////////////////////////////////////
// Get Host Lite
// //////////////////////////////////////////////////////////////////////////////
func (svc *Service) GetHostLite(ctx context.Context, id uint) (*fleet.Host, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host lite")
	}

	if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
		return nil, err
	}

	return host, nil
}

////////////////////////////////////////////////////////////////////////////////
// Get Host Summary
////////////////////////////////////////////////////////////////////////////////

type getHostSummaryRequest struct {
	TeamID       *uint   `query:"fleet_id,optional"`
	Platform     *string `query:"platform,optional"`
	LowDiskSpace *int    `query:"low_disk_space,optional"`
}

type getHostSummaryResponse struct {
	fleet.HostSummary
	Err error `json:"error,omitempty"`
}

func (r getHostSummaryResponse) Error() error { return r.Err }

func getHostSummaryEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostSummaryRequest)
	summary, err := svc.GetHostSummary(ctx, req.TeamID, req.Platform, req.LowDiskSpace)
	if err != nil {
		return getHostSummaryResponse{Err: err}, nil
	}

	resp := getHostSummaryResponse{
		HostSummary: *summary,
	}
	return resp, nil
}

func (svc *Service) GetHostSummary(ctx context.Context, teamID *uint, platform *string, lowDiskSpace *int) (*fleet.HostSummary, error) {
	if lowDiskSpace != nil {
		if *lowDiskSpace < 1 || *lowDiskSpace > 100 {
			svc.authz.SkipAuthorization(ctx)
			return nil, ctxerr.Wrap(
				ctx, badRequest(fmt.Sprintf("invalid low_disk_space threshold, must be between 1 and 100: %d", *lowDiskSpace)),
			)
		}
	}
	if err := svc.authz.Authorize(ctx, &fleet.Host{TeamID: teamID}, fleet.ActionList); err != nil {
		return nil, err
	}
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, fleet.ErrNoContext
	}
	filter := fleet.TeamFilter{User: vc.User, IncludeObserver: true, TeamID: teamID}

	if !license.IsPremium(ctx) {
		lowDiskSpace = nil
	}

	hostSummary, err := svc.ds.GenerateHostStatusStatistics(ctx, filter, svc.clock.Now(), platform, lowDiskSpace)
	if err != nil {
		return nil, err
	}

	labelsSummary, err := svc.ds.LabelsSummary(ctx, fleet.TeamFilter{})
	if err != nil {
		return nil, err
	}

	// TODO: should query for "All linux" label be updated to use `platform` from `os_version` table
	// so that the label tracks the way platforms are handled here in the host summary?
	var builtinLabels []*fleet.LabelSummary
	for _, l := range labelsSummary {
		if l.LabelType == fleet.LabelTypeBuiltIn {
			builtinLabels = append(builtinLabels, l)
		}
	}
	hostSummary.BuiltinLabels = builtinLabels

	return hostSummary, nil
}

////////////////////////////////////////////////////////////////////////////////
// Get Host By Identifier
////////////////////////////////////////////////////////////////////////////////

// GetHostByIDOrIdentifier returns the host that HostIDByIDOrIdentifier resolves. A host matched by id that the caller can't read is a
// denial.
func (svc *Service) GetHostByIDOrIdentifier(ctx context.Context, identifier string, opts fleet.HostDetailOptions) (*fleet.HostDetail, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, authz.GitOpsListError(ctx, fleet.GitOpsViewHostByIdentifierErrorMessage, err)
	}
	host, _, err := hostByIDOrIdentifier(ctx, svc, identifier, func(hostID uint) (*fleet.HostDetail, error) {
		return svc.GetHost(ctx, hostID, opts)
	})
	return host, err
}

func (svc *Service) HostIDByIDOrIdentifier(ctx context.Context, identifier string) (uint, error) {
	// Authorize before the lookup so a caller who can't list hosts can't probe which identifiers exist. The caller checks team access.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return 0, authz.GitOpsListError(ctx, fleet.GitOpsViewHostByIdentifierErrorMessage, err)
	}
	hostID, err := svc.ds.HostIDByIdentifier(ctx, identifier, fleet.HostIDByIdentifierOptions{MatchID: true})
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "get host id by id or identifier")
	}
	return hostID, nil
}

// hostByIDOrIdentifier calls get with the ID of the host that the :id path parameter of a host endpoint names, and returns its result and
// that ID. A number is tried as the host ID first, without a lookup, so a request by host ID costs what it did before identifiers were
// accepted. The identifier is looked up when it isn't a host ID, or when the call by ID is not found or forbidden and the identifier names
// another host, like one with a numeric serial. get should load the host before anything else that can be not found.
func hostByIDOrIdentifier[T any](ctx context.Context, svc fleet.Service, identifier string, get func(hostID uint) (T, error)) (T, uint, error) {
	// A larger number can't be a host ID, since hosts.id is an unsigned INT.
	id, parseErr := strconv.ParseUint(identifier, 10, 32)
	if parseErr != nil {
		hostID, err := svc.HostIDByIDOrIdentifier(ctx, identifier)
		if err != nil {
			var zero T
			return zero, 0, err
		}
		res, err := get(hostID)
		return res, hostID, err
	}

	res, err := get(uint(id))
	var forbidden *authz.Forbidden
	if !fleet.IsNotFound(err) && !errors.As(err, &forbidden) {
		return res, uint(id), err
	}
	// An existing host can be not found for something it doesn't have, like a recovery lock password, or forbidden to a caller who can't
	// see it. Some calls are also forbidden for a missing host, so they don't reveal which IDs exist. The lookup matches the host ID first,
	// so for an existing host it returns the same ID and the error stands. A caller who can't list hosts gets the error, as before
	// identifiers.
	hostID, lookupErr := svc.HostIDByIDOrIdentifier(ctx, identifier)
	switch {
	case lookupErr == nil && hostID != uint(id):
		res, err = get(hostID)
		return res, hostID, err
	case lookupErr != nil && !fleet.IsNotFound(lookupErr) && !errors.As(lookupErr, &forbidden):
		return res, uint(id), lookupErr
	}
	return res, uint(id), err
}

////////////////////////////////////////////////////////////////////////////////
// Delete Host
////////////////////////////////////////////////////////////////////////////////

type deleteHostRequest struct {
	ID uint `url:"id"`
}

type deleteHostResponse struct {
	Err error `json:"error,omitempty"`
}

func (r deleteHostResponse) Error() error { return r.Err }

func deleteHostEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*deleteHostRequest)
	err := svc.DeleteHost(ctx, req.ID)
	if err != nil {
		return deleteHostResponse{Err: err}, nil
	}
	return deleteHostResponse{}, nil
}

func (svc *Service) DeleteHost(ctx context.Context, id uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsListError(ctx, fleet.GitOpsDeleteHostErrorMessage, err)
	}

	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host for delete")
	}

	// Authorize again now that the host (and its team_id) is loaded. If the
	// caller can't even read this host, it's entirely outside their
	// visibility: report the same not-found error as a missing host above,
	// rather than a forbidden that would confirm the host exists on some
	// other team.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(id), "get host for delete")
	if err := svc.authz.AuthorizeOrNotFound(ctx, host, fleet.ActionDeleteHost, notFoundErr); err != nil {
		return authz.GitOpsFleetError(ctx, host.TeamID, fleet.GitOpsDeleteHostErrorMessage, err)
	}
	if err := checkTechnicianDeleteLicense(ctx, host); err != nil {
		return err
	}

	// Settle the host's Apple Business assignment before anything is written, so
	// the activity below can never claim a deletion that the restore path is
	// about to undo.
	checks, err := svc.checkDEPAssignmentsForDelete(ctx, []*fleet.Host{host})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking dep assignment before delete")
	}
	if c := checks[host.ID]; c.check == depDeleteUnverified {
		return ctxerr.Wrap(ctx,
			fleet.NewBadGatewayError(fleet.CantDeleteHostUnverifiedABMMessage, nil), "deleting host")
	}
	if err := svc.clearDisownedDEPAssignments(ctx, checks); err != nil {
		return err
	}

	if err := svc.ds.DeleteHost(ctx, id); err != nil {
		return ctxerr.Wrap(ctx, err, "delete host")
	}

	if err := svc.activitySvc.CleanupHostActivities(ctx, []uint{id}); err != nil {
		// Log and continue — host is already deleted, so aborting would be worse
		// than leaving orphaned activity_host_past rows.
		err = ctxerr.Wrap(ctx, err, "cleanup host activities after delete")
		svc.logger.ErrorContext(ctx, "failed to cleanup host activities", "err", err)
		ctxerr.Handle(ctx, err)
	}

	// Create activity for host deletion
	adminUser := authz.UserFromContext(ctx)
	if err := svc.NewActivity(
		ctx,
		adminUser,
		fleet.ActivityTypeDeletedHost{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
			HostSerial:      host.HardwareSerial,
			TriggeredBy:     fleet.DeletedHostTriggeredByManual,
		},
	); err != nil {
		return err
	}

	if fleet.ClassicMDMSupported(host.Platform) {
		mdmLifecycle := mdmlifecycle.New(svc.ds, svc.logger, svc.NewActivity)
		err = mdmLifecycle.Do(ctx, mdmlifecycle.HostOptions{
			Action:   mdmlifecycle.HostActionDelete,
			Platform: host.Platform,
			UUID:     host.UUID,
			Host:     host,
		})
		return ctxerr.Wrap(ctx, err, "performing MDM actions after delete")
	}

	return nil
}

func (svc *Service) CleanupExpiredHostsBatch(ctx context.Context, batchSize int) ([]fleet.DeletedHostDetails, error) {
	hostDetails, err := svc.ds.CleanupExpiredHostsBatch(ctx, batchSize)
	if err != nil {
		return nil, err
	}

	if len(hostDetails) > 0 {
		hostIDs := make([]uint, 0, len(hostDetails))
		for _, h := range hostDetails {
			hostIDs = append(hostIDs, h.ID)
		}
		if err := svc.activitySvc.CleanupHostActivities(ctx, hostIDs); err != nil {
			err = ctxerr.Wrap(ctx, err, "cleanup host activities after expired host deletion")
			svc.logger.ErrorContext(ctx, "failed to cleanup host activities", "err", err)
			ctxerr.Handle(ctx, err)
		}
	}

	// Create activities for each deleted host
	for _, hostDetail := range hostDetails {
		if err := svc.NewActivity(
			ctx,
			nil, // Fleet automation user
			fleet.ActivityTypeDeletedHost{
				HostID:           hostDetail.ID,
				HostDisplayName:  hostDetail.DisplayName,
				HostSerial:       hostDetail.Serial,
				TriggeredBy:      fleet.DeletedHostTriggeredByExpiration,
				HostExpiryWindow: &hostDetail.HostExpiryWindow,
			},
		); err != nil {
			return nil, err
		}
	}

	return hostDetails, nil
}

////////////////////////////////////////////////////////////////////////////////
// Add Hosts to Team
////////////////////////////////////////////////////////////////////////////////

type addHostsToTeamRequest struct {
	TeamID  *uint  `json:"fleet_id"`
	HostIDs []uint `json:"hosts"`
}

type addHostsToTeamResponse struct {
	Err error `json:"error,omitempty"`
}

func (r addHostsToTeamResponse) Error() error { return r.Err }

func addHostsToTeamEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*addHostsToTeamRequest)
	err := svc.AddHostsToTeam(ctx, req.TeamID, req.HostIDs)
	if err != nil {
		return addHostsToTeamResponse{Err: err}, nil
	}

	return addHostsToTeamResponse{}, err
}

// authorizeHostSourceTeams checks that the caller is permitted to transfer
// hosts out of their current (source) teams. A host the caller can't even
// read is reported as not found rather than forbidden, so a transfer request
// can't be used to confirm that a host ID exists on some other team.
func (svc *Service) authorizeHostSourceTeams(ctx context.Context, hosts []*fleet.Host) error {
	seenTeamIDs := make(map[uint]struct{})
	var checkedNoTeam bool
	for _, h := range hosts {
		if h.TeamID == nil { // "No Team" team / "Unassigned" fleet
			if checkedNoTeam {
				continue
			}
			checkedNoTeam = true
		} else {
			if _, ok := seenTeamIDs[*h.TeamID]; ok {
				continue
			}
			seenTeamIDs[*h.TeamID] = struct{}{}
		}

		notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(h.ID), "get host for transfer")
		if err := svc.authz.AuthorizeOrNotFound(ctx, &fleet.Host{TeamID: h.TeamID}, fleet.ActionTransferHost, notFoundErr); err != nil {
			return authz.GitOpsFleetError(ctx, h.TeamID, fleet.GitOpsTransferHostErrorMessage, err)
		}
	}
	return nil
}

// authorizeHostTransferDestination checks that the caller can transfer hosts
// into teamID (nil for "Unassigned"). Every role that can transfer hosts can
// also list them, so the list check only stops GitOps users, before any host
// is looked up.
func (svc *Service) authorizeHostTransferDestination(ctx context.Context, teamID *uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsListError(ctx, fleet.GitOpsTransferHostErrorMessage, err)
	}
	if err := svc.authz.Authorize(ctx, &fleet.Host{TeamID: teamID}, fleet.ActionTransferHost); err != nil {
		return authz.GitOpsFleetError(ctx, teamID, fleet.GitOpsTransferHostErrorMessage, err)
	}
	return nil
}

func (svc *Service) AddHostsToTeam(ctx context.Context, teamID *uint, hostIDs []uint) error {
	if err := svc.authorizeHostTransferDestination(ctx, teamID); err != nil {
		return err
	}

	hostIDs = server.RemoveDuplicatesFromSlice(hostIDs)

	// Authorize transfer access to the source teams of the hosts being transferred.
	// Read from the primary so a host enrolled moments ago isn't reported as
	// missing by a lagging replica, and so authorization sees the same state
	// the transfer below will write against.
	hosts, err := svc.ds.ListHostsLiteByIDs(ctxdb.RequirePrimary(ctx, true), hostIDs)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "list hosts by IDs for source team authorization (team_id: %v, host_count: %d)", teamID, len(hostIDs))
	}
	// An unknown ID must fail the same way as a host outside the caller's visibility.
	found := make(map[uint]struct{}, len(hosts))
	for _, h := range hosts {
		found[h.ID] = struct{}{}
	}
	for _, id := range hostIDs {
		if _, ok := found[id]; !ok {
			return ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(id), "get host for transfer")
		}
	}
	if err := svc.authorizeHostSourceTeams(ctx, hosts); err != nil {
		return err
	}

	if err := svc.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, hostIDs)); err != nil {
		return err
	}

	androidUUIDs, err := svc.ds.ListMDMAndroidUUIDsToHostIDs(ctx, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list mdm android uuids to host ids")
	}
	if len(androidUUIDs) > 0 {
		destTeamID := uint(0)
		if teamID != nil {
			destTeamID = *teamID
		}
		for hostUUID := range androidUUIDs {
			if _, err := svc.ds.CreatePendingCertificateTemplatesForNewHost(ctx, hostUUID, destTeamID); err != nil {
				return ctxerr.Wrap(ctx, err, "create pending certificate templates for transferred android host")
			}
		}
		uuids := make([]string, 0, len(androidUUIDs))
		for u := range androidUUIDs {
			uuids = append(uuids, u)
		}
		if err := svc.ds.UpdateTeamIDOnAndroidDevices(ctx, uuids, teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "sync android_devices team_id on transfer")
		}
		// Flag the Fleet agent for resend, so the Android app reconciler will send it with the new fleet's enroll secret
		err = svc.ds.SetHostAndroidSoftwareInstallsNeedsResend(ctx, slices.Collect(maps.Values(androidUUIDs)), nil, new(svc.config.MDM.AndroidAgent.Package))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "flag android agent for resend after transfer")
		}
	}

	if _, err := svc.ds.BulkSetPendingMDMHostProfiles(ctx, hostIDs, nil, nil, nil); err != nil {
		return ctxerr.Wrap(ctx, err, "bulk set pending host profiles")
	}
	serials, err := svc.ds.ListMDMAppleDEPSerialsInHostIDs(ctx, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list mdm dep serials in host ids")
	}
	if len(serials) > 0 {
		if _, err := worker.QueueMacosSetupAssistantJob(
			ctx,
			svc.ds,
			svc.logger,
			worker.MacosSetupAssistantHostsTransferred,
			teamID,
			serials...,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "queue macos setup assistant hosts transferred job")
		}
	}

	// If there are any Android hosts, update their available apps.
	if len(androidUUIDs) > 0 {
		enterprise, err := svc.ds.GetEnterprise(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get android enterprise")
		}

		if err := worker.QueueBulkSetAndroidAppsAvailableForHosts(ctx, svc.ds, svc.logger, androidUUIDs, enterprise.Name(), svc.config.MDM.AndroidBatchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "queue bulk set available android apps for hosts job")
		}
	}

	return svc.createTransferredHostsActivity(ctx, teamID, hostIDs, nil)
}

// creates the transferred hosts activity if hosts were transferred, taking
// care of loading the team name and the hosts names if necessary (hostNames
// may be passed as empty if they were not available to the caller, such as in
// AddHostsToTeam, while it may be provided if available, such as in
// AddHostsToTeamByFilter).
func (svc *Service) createTransferredHostsActivity(ctx context.Context, teamID *uint, hostIDs []uint, hostNames []string) error {
	if len(hostIDs) == 0 {
		return nil
	}

	var teamName *string
	if teamID != nil {
		tm, err := svc.ds.TeamLite(ctx, *teamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get team for activity")
		}
		teamName = &tm.Name
	}

	if len(hostNames) == 0 {
		hosts, err := svc.ds.ListHostsLiteByIDs(ctx, hostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list hosts by ids")
		}

		// Derive the activity's host IDs and names exclusively from the hosts
		// that actually exist. IDs that don't resolve to a host (e.g. a host
		// deleted right after the transfer) are excluded so they can't be
		// injected into the audit trail.
		hostIDs = make([]uint, 0, len(hosts))
		hostNames = make([]string, 0, len(hosts))
		for _, h := range hosts {
			hostIDs = append(hostIDs, h.ID)
			hostNames = append(hostNames, h.DisplayName())
		}

		// If none of the requested hosts exist, there's nothing to record.
		if len(hostIDs) == 0 {
			return nil
		}
	}

	if err := svc.NewActivity(
		ctx,
		authz.UserFromContext(ctx),
		fleet.ActivityTypeTransferredHostsToTeam{
			TeamID:           teamID,
			TeamName:         teamName,
			HostIDs:          hostIDs,
			HostDisplayNames: hostNames,
		},
	); err != nil {
		return ctxerr.Wrap(ctx, err, "create transferred_hosts activity")
	}
	return nil
}

////////////////////////////////////////////////////////////////////////////////
// Add Hosts to Team by Filter
////////////////////////////////////////////////////////////////////////////////

type addHostsToTeamByFilterRequest struct {
	TeamID  *uint                   `json:"fleet_id"`
	Filters *map[string]interface{} `json:"filters"`
}

type addHostsToTeamByFilterResponse struct {
	Err error `json:"error,omitempty"`
}

func (r addHostsToTeamByFilterResponse) Error() error { return r.Err }

func addHostsToTeamByFilterEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*addHostsToTeamByFilterRequest)
	err := svc.AddHostsToTeamByFilter(ctx, req.TeamID, req.Filters)
	if err != nil {
		return addHostsToTeamByFilterResponse{Err: err}, nil
	}

	return addHostsToTeamByFilterResponse{}, err
}

func (svc *Service) AddHostsToTeamByFilter(ctx context.Context, teamID *uint, filters *map[string]interface{}) error {
	if err := svc.authorizeHostTransferDestination(ctx, teamID); err != nil {
		return err
	}

	opt, lid, err := hostListOptionsFromFilters(filters)
	if err != nil {
		return err
	}

	if opt == nil {
		return &fleet.BadRequestError{Message: "filters must be specified"}
	}

	hostIDs, hostNames, hosts, err := svc.hostIDsAndNamesFromFilters(ctx, *opt, lid)
	if err != nil {
		return err
	}
	if len(hostIDs) == 0 {
		return nil
	}

	// Authorize transfer access for the source teams of the hosts being transferred.
	if err := svc.authorizeHostSourceTeams(ctx, hosts); err != nil {
		return err
	}

	// Apply the team to the selected hosts.
	if err := svc.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, hostIDs)); err != nil {
		return err
	}

	// Create pending certificate template records for Android hosts before
	// marking profiles pending
	androidUUIDs, err := svc.ds.ListMDMAndroidUUIDsToHostIDs(ctx, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list mdm android uuids to host ids")
	}
	if len(androidUUIDs) > 0 {
		destTeamID := uint(0)
		if teamID != nil {
			destTeamID = *teamID
		}
		for hostUUID := range androidUUIDs {
			if _, err := svc.ds.CreatePendingCertificateTemplatesForNewHost(ctx, hostUUID, destTeamID); err != nil {
				return ctxerr.Wrap(ctx, err, "create pending certificate templates for transferred android host")
			}
		}
		uuids := make([]string, 0, len(androidUUIDs))
		for u := range androidUUIDs {
			uuids = append(uuids, u)
		}
		if err := svc.ds.UpdateTeamIDOnAndroidDevices(ctx, uuids, teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "sync android_devices team_id on transfer")
		}
		// Flag the Fleet agent for resend, so the Android app reconciler will send it with the new fleet's enroll secret
		err = svc.ds.SetHostAndroidSoftwareInstallsNeedsResend(ctx, slices.Collect(maps.Values(androidUUIDs)), nil, new(svc.config.MDM.AndroidAgent.Package))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "flag android agent for resend after transfer")
		}
	}

	if _, err := svc.ds.BulkSetPendingMDMHostProfiles(ctx, hostIDs, nil, nil, nil); err != nil {
		return ctxerr.Wrap(ctx, err, "bulk set pending host profiles")
	}
	serials, err := svc.ds.ListMDMAppleDEPSerialsInHostIDs(ctx, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list mdm dep serials in host ids")
	}
	if len(serials) > 0 {
		if _, err := worker.QueueMacosSetupAssistantJob(
			ctx,
			svc.ds,
			svc.logger,
			worker.MacosSetupAssistantHostsTransferred,
			teamID,
			serials...,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "queue macos setup assistant hosts transferred job")
		}
	}

	// If there are any Android hosts, update their available apps.
	if len(androidUUIDs) > 0 {
		enterprise, err := svc.ds.GetEnterprise(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get android enterprise")
		}

		if err := worker.QueueBulkSetAndroidAppsAvailableForHosts(ctx, svc.ds, svc.logger, androidUUIDs, enterprise.Name(), svc.config.MDM.AndroidBatchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "queue bulk set available android apps for hosts job")
		}
	}

	return svc.createTransferredHostsActivity(ctx, teamID, hostIDs, hostNames)
}

////////////////////////////////////////////////////////////////////////////////
// Refetch Host
////////////////////////////////////////////////////////////////////////////////

type refetchHostRequest struct {
	ID uint `url:"id"`
}

type refetchHostResponse struct {
	Err error `json:"error,omitempty"`
}

func (r refetchHostResponse) Error() error {
	return r.Err
}

func refetchHostEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*refetchHostRequest)
	err := svc.RefetchHost(ctx, req.ID)
	if err != nil {
		return refetchHostResponse{Err: err}, nil
	}
	return refetchHostResponse{}, nil
}

func (svc *Service) RefetchHost(ctx context.Context, id uint) error {
	var host *fleet.Host
	var platform string
	// iOS and iPadOS refetch are not authenticated with device token because these devices do not have Fleet Desktop,
	// so we don't handle that case
	if !svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) &&
		!svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL) {
		var err error
		if err = svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
			return err
		}

		host, err = svc.ds.HostLite(ctx, id)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "find host for refetch")
		}

		// We verify fleet.ActionRead instead of fleet.ActionWrite because we want to allow
		// observers to be able to refetch hosts.
		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return err
		}

		platform = host.Platform
	} else if deviceHost, ok := hostctx.FromContext(ctx); ok {
		// The device-authenticated routes resolve the host during authentication and
		// leave it here, so the platform is available without another read. It is kept
		// out of `host` so the iOS MDM commands below stay off the device path.
		platform = deviceHost.Platform
	}

	// Android hosts report their data through AMAPI whenever it changes, so there is
	// nothing to refetch on demand. The Host details page hides the Refetch button for
	// them; reject the request here too so API callers get an explanation instead of a
	// success response that never refetches anything.
	if fleet.IsAndroidPlatform(platform) {
		return ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: "Refetch is not supported for Android hosts. Android hosts sync data automatically when it changes.",
		})
	}

	if err := svc.ds.UpdateHostRefetchRequested(ctx, id, true); err != nil {
		return ctxerr.Wrap(ctx, err, "save host")
	}

	if host != nil && fleet.IsAppleMDMOnlyPlatform(host.Platform) {
		// Get MDM commands already sent
		commands, err := svc.ds.GetHostMDMCommands(ctx, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host MDM commands")
		}
		doAppRefetch := true
		doDeviceInfoRefetch := true
		doCertsRefetch := true
		for _, cmd := range commands {
			switch cmd.CommandType {
			case fleet.RefetchDeviceCommandUUIDPrefix:
				doDeviceInfoRefetch = false
			case fleet.RefetchAppsCommandUUIDPrefix:
				doAppRefetch = false
			case fleet.RefetchCertsCommandUUIDPrefix:
				doCertsRefetch = false
			}
		}
		if !doAppRefetch && !doDeviceInfoRefetch && !doCertsRefetch {
			// Nothing to do.
			return nil
		}

		err = svc.verifyMDMConfiguredAndConnected(ctx, host)
		if err != nil {
			return err
		}

		hostMDM, err := svc.ds.GetHostMDM(ctx, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host MDM info")
		}

		// Each tracking row is written BEFORE its command is enqueued so a fast
		// device ack can't race the insert and leave an orphaned row that would
		// block future refetches. The nano enqueue is a single transaction, so
		// on enqueue failure nothing was queued and the row is removed again;
		// if only the APNs notification failed the command is durably queued
		// and the row must stay.
		trackAndSend := func(commandType, commandUUID, wrapMsg string, enqueue func() error) error {
			hostCmd := fleet.HostMDMCommand{
				HostID:      host.ID,
				CommandType: commandType,
				CommandUUID: commandUUID,
			}
			if err := svc.ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{hostCmd}); err != nil {
				return ctxerr.Wrap(ctx, err, "add host mdm command")
			}
			if err := enqueue(); err != nil {
				if _, isNotifErr := errors.AsType[*apple_mdm.NotificationFailedError](err); !isNotifErr {
					if rmErr := svc.ds.RemoveHostMDMCommand(ctx, hostCmd); rmErr != nil {
						svc.logger.ErrorContext(ctx, "untrack host mdm command after enqueue failure",
							"err", rmErr, "host_id", host.ID, "command_type", commandType)
					}
				}
				return ctxerr.Wrap(ctx, err, wrapMsg)
			}
			return nil
		}

		cmdUUID := uuid.NewString()
		if doAppRefetch {
			isBYOD := !hostMDM.InstalledFromDep
			fullUUID := fleet.RefetchAppsCommandUUIDPrefix + cmdUUID
			err = trackAndSend(fleet.RefetchAppsCommandUUIDPrefix, fullUUID, "refetch apps with MDM", func() error {
				return svc.mdmAppleCommander.InstalledApplicationList(ctx, []string{host.UUID}, fullUUID, isBYOD)
			})
			if err != nil {
				return err
			}
		}

		if doCertsRefetch {
			fullUUID := fleet.RefetchCertsCommandUUIDPrefix + cmdUUID
			err = trackAndSend(fleet.RefetchCertsCommandUUIDPrefix, fullUUID, "refetch certs with MDM", func() error {
				return svc.mdmAppleCommander.CertificateList(ctx, []string{host.UUID}, fullUUID)
			})
			if err != nil {
				return err
			}
		}

		if doDeviceInfoRefetch {
			// DeviceInformation is last because the refetch response clears the refetch_requested flag
			fullUUID := fleet.RefetchDeviceCommandUUIDPrefix + cmdUUID
			err = trackAndSend(fleet.RefetchDeviceCommandUUIDPrefix, fullUUID, "refetch host with MDM", func() error {
				keySet := apple_mdm.DeviceInformationKeySetForHost(host.Platform, hostMDM.IsPersonalEnrollment)
				return svc.mdmAppleCommander.DeviceInformation(ctx, []string{host.UUID}, fullUUID, keySet)
			})
			if err != nil {
				return err
			}
		}

		adeData, err := svc.ds.GetHostDEPAssignment(ctx, host.ID)
		if err != nil && !fleet.IsNotFound(err) {
			return ctxerr.Wrap(ctx, err, "refetch host: get host DEP assignment")
		}

		lwStatus, err := svc.ds.GetHostLockWipeStatus(ctx, host)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "refetch host: get host location data")
		}

		// Apple TV has no lost mode, so there is no location to ask for.
		if !fleet.IsAppleTVPlatform(host.Platform) && adeData.IsDEPAssignedToFleet() && lwStatus.IsLocked() {
			err = svc.mdmAppleCommander.DeviceLocation(ctx, []string{host.UUID}, cmdUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "refetch host: get location with MDM")
			}
		}
	}

	return nil
}

func (svc *Service) verifyMDMConfiguredAndConnected(ctx context.Context, host *fleet.Host) error {
	if err := svc.VerifyMDMAppleConfigured(ctx); err != nil {
		if errors.Is(err, fleet.ErrMDMNotConfigured) {
			err = fleet.NewInvalidArgumentError("id", fleet.AppleMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
		}
		return ctxerr.Wrap(ctx, err, "check macOS MDM enabled")
	}
	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
	}
	if !connected {
		return ctxerr.Wrap(ctx,
			fleet.NewInvalidArgumentError("id", "Host does not have MDM turned on."))
	}
	return nil
}

// omitHostSoftwareAITool clears the ai_tool field, which is Fleet Premium, so it's omitted on Free.
// That also hides software flagged before a downgrade, since the flag is never reset in the database.
func omitHostSoftwareAITool(software []fleet.HostSoftwareEntry) {
	for i := range software {
		software[i].AITool = nil
	}
}

func (svc *Service) getHostDetails(ctx context.Context, host *fleet.Host, opts fleet.HostDetailOptions) (*fleet.HostDetail, error) {
	if !opts.ExcludeSoftware {
		if err := svc.ds.LoadHostSoftware(ctx, host, opts.IncludeCVEScores); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load host software")
		}
		if !license.IsPremium(ctx) {
			omitHostSoftwareAITool(host.HostSoftware.Software)
		}
	}

	if host.HostSoftware.Software == nil {
		host.HostSoftware.Software = []fleet.HostSoftwareEntry{}
	}

	// BYOD/personal enrollments never receive the device vitals fields (see
	// byodDeviceInformationQueryKeys in server/mdm/apple/commander.go), so
	// there's nothing to load.
	isPersonalEnrollment := host.MDM.EnrollmentStatus != nil && fleet.IsPersonalEnrollmentStatus(*host.MDM.EnrollmentStatus)
	if fleet.IsAppleMDMOnlyPlatform(host.Platform) && !isPersonalEnrollment {
		if err := svc.ds.LoadHostMDMAppleDeviceVitals(ctx, host); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load host mdm apple device vitals")
		}
	}

	if fleet.IsAndroidPlatform(host.FleetPlatform()) {
		if err := svc.ds.LoadHostMDMAndroidDeviceVitals(ctx, host); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load host mdm android device vitals")
		}
		// A personally-owned host must never surface a phone number or a
		// hardware radio identifier. AMAPI only reports telephonyInfos, imei
		// and meid for fully managed devices and ingestion drops them for an
		// explicitly personally-owned one, but ingestion works off the
		// device-reported ownership, which AMAPI may omit; Fleet's own
		// enrollment record is the authoritative classification, so the
		// response is gated on that.
		//
		// EnrollmentStatus alone is not enough: it comes from a generated
		// column that reads "Off" as soon as the host unenrolls, while the
		// vitals row outlives the enrollment (it's only dropped when the host
		// is deleted). IsPersonalEnrollment is deliberately kept on
		// unenrollment, so it's what identifies a BYOD device afterwards.
		if isPersonalEnrollment || host.MDM.IsPersonalEnrollment {
			host.TelephonyInfos = nil
			host.IMEI = nil
			host.MEID = nil
		}
	}

	labels, err := svc.ds.ListLabelsForHost(ctx, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get labels for host")
	}

	bats, err := svc.ds.ListHostBatteries(ctx, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get batteries for host")
	}

	mws, err := svc.ds.ListUpcomingHostMaintenanceWindows(ctx, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list upcoming host maintenance windows")
	}
	// we are only interested in the next maintenance window. There should only be one for now, anyway.
	var nextMw *fleet.HostMaintenanceWindow
	if len(mws) > 0 {
		nextMw = mws[0]
	}

	// nil TimeZone is okay
	if nextMw != nil && nextMw.TimeZone != nil {
		// return the start time in the local timezone of the host's associated google calendar user
		gCalLoc, err := time.LoadLocation(*nextMw.TimeZone)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "list upcoming host maintenance windows - invalid google calendar timezone")
		}
		nextMw.StartsAt = nextMw.StartsAt.In(gCalLoc)
	}

	var policies *[]*fleet.HostPolicy
	if opts.IncludePolicies {
		hp, err := svc.ds.ListPoliciesForHost(ctx, host)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get policies for host")
		}
		if hp == nil {
			hp = []*fleet.HostPolicy{}
		}
		policies = &hp
	}

	// Calculate the number of failing policies for the host based on the returned policies to
	// avoid discrepancies due to read replica delay.
	var failingPolicies, failingUnhiddenPolicies, hiddenPolicies uint64
	if policies != nil {
		visible := make([]*fleet.HostPolicy, 0, len(*policies))
		for _, p := range *policies {
			if p == nil {
				continue
			}
			if p.Hidden {
				hiddenPolicies++
			}
			if p.Response == "fail" {
				failingPolicies++
				if !p.Hidden {
					failingUnhiddenPolicies++
				}
			}
			if !opts.ExcludeHiddenPolicies || !p.Hidden {
				visible = append(visible, p)
			}
		}
		policies = &visible
	}
	host.HostIssues.FailingPoliciesCount = failingPolicies
	if license.IsPremium(ctx) {
		host.HostIssues.FailingUnhiddenPoliciesCount = &failingUnhiddenPolicies
		host.HostIssues.HiddenPoliciesCount = &hiddenPolicies
	}

	// If Fleet MDM is enabled and configured, we want to include MDM profiles,
	// disk encryption status, and macOS setup details for non-linux hosts.
	ac, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config for host mdm details")
	}

	var profiles []fleet.HostMDMProfile
	var mdmLastEnrollment *time.Time
	var mdmLastCheckedIn *time.Time
	var mdmEnrollmentType *string
	var mdmHardwareAttested bool

	// Read nano_enrollments for Apple hosts regardless of MDM config so
	// /hosts/{id} matches /hosts (list joins nano_enrollments unconditionally
	// and can surface a timestamp after MDM has been turned off). The block
	// below still gates disk-encryption/profile reads on config, but the
	// pre-read struct feeds LastMDMCheckedInAt / LastMDMEnrolledAt /
	// HardwareAttested / BootstrapTokenEscrowed / EnrollmentType uniformly.
	var appleNanoDetails *fleet.NanoMDMEnrollmentDetails
	if fleet.IsApplePlatform(host.Platform) {
		appleNanoDetails, err = svc.ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host mdm enrollment times")
		}
		if appleNanoDetails != nil {
			// Mobile-only Enabled gate so /hosts/{id} matches /hosts (nesm
			// join filters enabled=1) for checked-out mobile enrollments.
			// macOS keeps surfacing LastMDMSeenTime regardless.
			if !fleet.IsAppleMDMOnlyPlatform(host.Platform) || appleNanoDetails.Enabled {
				mdmLastCheckedIn = appleNanoDetails.LastMDMSeenTime
			}
			mdmLastEnrollment = appleNanoDetails.LastMDMEnrollmentTime
			mdmHardwareAttested = appleNanoDetails.HardwareAttested
			if appleNanoDetails.EnrollmentType != "" {
				mdmEnrollmentType = &appleNanoDetails.EnrollmentType
			}
		}
	}

	if ac.MDM.EnabledAndConfigured || ac.MDM.WindowsEnabledAndConfigured || ac.MDM.AndroidEnabledAndConfigured {
		host.MDM.OSSettings = &fleet.HostMDMOSSettings{}
		switch host.Platform {
		case "windows":
			if !ac.MDM.WindowsEnabledAndConfigured {
				break
			}

			if license.IsPremium(ctx) {
				// we include disk encryption status only for premium so initialize it to default struct
				host.MDM.OSSettings.DiskEncryption = fleet.HostMDMDiskEncryption{}
				// ensure host mdm info is loaded (we don't know if our caller populated it)
				_, err := svc.ds.GetHostMDM(ctx, host.ID)
				switch {
				case err != nil && fleet.IsNotFound(err):
					// assume host is unmanaged, log for debugging, and move on
					svc.logger.DebugContext(ctx, "cannot determine bitlocker status because no mdm info for host", "host_id", host.ID)
				case err != nil:
					return nil, ctxerr.Wrap(ctx, err, "ensure host mdm info")
				default:
					hde, err := svc.ds.GetMDMWindowsBitLockerStatus(ctx, host)
					if err != nil {
						return nil, ctxerr.Wrap(ctx, err, "get host mdm bitlocker status")
					}
					if hde != nil {
						// overwrite the default disk encryption status
						host.MDM.OSSettings.DiskEncryption = *hde
					}
				}
			}

			if err := svc.populateManagedLocalAccountStatus(ctx, host); err != nil {
				return nil, err
			}

			// Profiles are keyed by UUID, so a host sharing its UUID with the owner, possibly in another fleet, must not show them.
			ownerID, err := svc.ds.GetWindowsMDMUUIDOwner(ctx, host.UUID)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "get windows mdm owner of host uuid")
			}
			var profs []fleet.HostMDMWindowsProfile
			if ownerID == 0 || ownerID == host.ID {
				profs, err = svc.ds.GetHostMDMWindowsProfiles(ctx, host.UUID)
				if err != nil {
					return nil, ctxerr.Wrap(ctx, err, "get host mdm windows profiles")
				}
			}
			if profs == nil {
				profs = []fleet.HostMDMWindowsProfile{}
			}
			for _, p := range profs {
				p.Detail = fleet.HostMDMProfileDetail(p.Detail).Message()
				profiles = append(profiles, p.ToHostMDMProfile())
			}
		case "android":
			if !ac.MDM.AndroidEnabledAndConfigured {
				break
			}

			profs, err := svc.ds.GetHostMDMAndroidProfiles(ctx, host.UUID)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "get host mdm android profiles")
			}
			if profs == nil {
				profs = []fleet.HostMDMAndroidProfile{}
			}
			for _, p := range profs {
				p.Detail = fleet.HostMDMProfileDetail(p.Detail).Message()
				profiles = append(profiles, p.ToHostMDMProfile())
			}

			// Retrieve certificate templates associated with the host and marshal them into
			// HostMDMProfile structs so that we can display them in the list of OS Settings items.
			hCertTemplates, err := svc.ds.GetHostCertificateTemplates(ctx, host.UUID)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "get host certificate templates")
			}
			for _, ct := range hCertTemplates {
				profiles = append(profiles, ct.ToHostMDMProfile())
			}

		case "darwin", "ios", "ipados", "tvos":
			if ac.MDM.EnabledAndConfigured {
				profs, err := svc.ds.GetHostMDMAppleProfiles(ctx, host.UUID)
				if err != nil {
					return nil, ctxerr.Wrap(ctx, err, "get host mdm profiles")
				}

				diskEncryptionConfig, err := svc.ds.GetConfigEnableDiskEncryption(ctx, host.TeamID)
				if err != nil {
					return nil, ctxerr.Wrap(ctx, err, "get host disk encryption settings")
				}
				// determine disk encryption and action required from profiles, key
				// status and disk state.
				host.MDM.PopulateOSSettingsAndMacOSSettings(profs, mobileconfig.FleetFileVaultPayloadIdentifier, diskEncryptionConfig, host.DiskEncryptionEnabled)

				// populate host-name template enforcement status (macOS, iOS, iPadOS).
				// Omitted entirely when the host has no enforcement row.
				dnEnforcement, err := svc.ds.GetHostDeviceNameEnforcement(ctx, host.UUID)
				if err != nil && !fleet.IsNotFound(err) {
					return nil, ctxerr.Wrap(ctx, err, "get host device name enforcement")
				}
				if dnEnforcement != nil {
					// A NULL DB status is a queued row waiting; it renders as pending
					status := fleet.HostNameSettingPending
					if dnEnforcement.Status != nil {
						status = fleet.HostNameSettingStatus(*dnEnforcement.Status)
					}
					host.MDM.OSSettings.HostName = &fleet.HostMDMHostNameSetting{
						Status: status,
						Detail: dnEnforcement.Detail,
					}
				}

				// populate recovery lock password status for macOS hosts
				if host.Platform == "darwin" {
					rlpStatus, err := svc.ds.GetHostRecoveryLockPasswordStatus(ctx, host.UUID)
					if err != nil {
						return nil, ctxerr.Wrap(ctx, err, "get host recovery lock password status")
					}
					if rlpStatus != nil {
						rlpStatus.PopulateStatus()
						host.MDM.OSSettings.RecoveryLockPassword = *rlpStatus
					}

					if err := svc.populateManagedLocalAccountStatus(ctx, host); err != nil {
						return nil, err
					}
				}

				for _, p := range profs {
					if p.Identifier == mobileconfig.FleetFileVaultPayloadIdentifier {
						p.Status = host.MDM.ProfileStatusFromDiskEncryptionState(p.Status)
						p.OperationType = host.MDM.ProfileOperationFromDiskEncryptionState(p.OperationType)
					}
					p.Detail = fleet.HostMDMProfileDetail(p.Detail).Message()
					profiles = append(profiles, p.ToHostMDMProfile(host.Platform))
				}

				// Appended after the OS settings summary above so not-yet-installed opt-in profiles don't count as pending.
				if host.Platform == "darwin" && license.IsPremium(ctx) {
					available, err := svc.availableSelfServiceAppleProfiles(ctx, host, profs)
					if err != nil {
						return nil, err
					}
					for _, p := range available {
						profiles = append(profiles, p.ToHostMDMProfile(host.Platform))
					}
				}

				// Nano details were read above the outer MDM guard; reuse the
				// pre-read struct for the fields that only make sense when
				// Apple MDM is on (bootstrap token escrow).
				if host.Platform == "darwin" && appleNanoDetails != nil {
					host.MDM.BootstrapTokenEscrowed = &appleNanoDetails.BootstrapTokenEscrowed
				}
			}
		}
	}
	host.MDM.Profiles = &profiles

	isHDEKArchived, err := svc.ds.IsHostDiskEncryptionKeyArchived(ctx, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "check if host disk encryption key is archived")
	}
	host.MDM.EncryptionKeyArchived = &isHDEKArchived

	if host.IsLUKSSupported() {
		// since Linux hosts don't require MDM to be enabled & configured, explicitly check that disk encryption is
		// enabled for the host's team
		diskEncryptionConfig, err := svc.ds.GetConfigEnableDiskEncryption(ctx, host.TeamID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host disk encryption enabled setting")
		}
		if diskEncryptionConfig.LinuxEscrowEnabled {
			status, err := svc.LinuxHostDiskEncryptionStatus(ctx, *host)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "get host disk encryption status")
			}
			host.MDM.OSSettings = &fleet.HostMDMOSSettings{
				DiskEncryption: status,
			}

			if status.Status != nil && *status.Status == fleet.DiskEncryptionVerified {
				host.MDM.EncryptionKeyAvailable = true
			}
		} else {
			// Linux hosts only have OS settings via the disk-encryption (LUKS)
			// path above. When disk encryption isn't enabled, clear the stray
			// empty struct initialized at the top of this method (which runs
			// whenever any platform's MDM is enabled & configured) so the API
			// reports no OS settings instead of an empty object.
			host.MDM.OSSettings = nil
		}
	}

	var macOSSetup *fleet.HostMDMMacOSSetup
	if ac.MDM.EnabledAndConfigured && license.IsPremium(ctx) {
		macOSSetup, err = svc.ds.GetHostMDMMacOSSetup(ctx, host.ID)
		if err != nil {
			if !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get host mdm macos setup")
			}
			// TODO(Sarah): What should we do for not found? Should we return an empty struct or nil?
			macOSSetup = &fleet.HostMDMMacOSSetup{}
		}
	}
	host.MDM.MacOSSetup = macOSSetup

	mdmActions, err := svc.ds.GetHostLockWipeStatus(ctx, host)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host mdm lock/wipe status")
	}

	host.MDM.DeviceStatus = ptr.String(string(mdmActions.DeviceStatus()))
	host.MDM.PendingAction = ptr.String(string(mdmActions.PendingAction()))
	suppressAndroidBYODWipeStatus(host)
	if host.FleetPlatform() == "android" {
		host.MDM.UnlockPINAvailable = new(mdmActions.IsAndroidUnlockPINAvailable())
	}

	// Populate wipe/lock/clear_passcode allowed flags for manually-enrolled Apple hosts.
	if fleet.IsApplePlatform(host.Platform) &&
		host.MDM.EnrollmentStatus != nil &&
		(*host.MDM.EnrollmentStatus == fleet.MDMEnrollmentStatusManual ||
			fleet.IsPersonalEnrollmentStatus(*host.MDM.EnrollmentStatus)) {
		perms, err := svc.ds.GetHostMDMAppleEnrollmentPermissions(ctx, host.UUID)
		if err != nil && !fleet.IsNotFound(err) {
			return nil, ctxerr.Wrap(ctx, err, "get host mdm apple enrollment permissions")
		}
		rights := apple_mdm.MDMAccessRightAll
		if perms != nil {
			rights = perms.AccessRights
		}
		wipeAllowed := rights&apple_mdm.MDMAccessRightDeviceErase != 0
		lockAllowed := rights&apple_mdm.MDMAccessRightDeviceLock != 0
		host.MDM.WipeAllowed = &wipeAllowed
		host.MDM.LockAllowed = &lockAllowed
		host.MDM.ClearPasscodeAllowed = &lockAllowed // same bit as lock
	}

	host.Policies = policies

	endUsers, err := fleet.GetEndUsers(ctx, svc.ds, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get end users for host")
	}
	host.EndUsers = endUsers

	conditionalAccessBypassedAt, err := svc.ds.ConditionalAccessBypassedAt(ctx, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get conditional access bypass status")
	}
	conditionalAccessBypassed := conditionalAccessBypassedAt != nil

	var googleDeviceID *string
	if fleet.IsMobilePlatform(host.Platform) {
		id, err := svc.ds.GetHostGoogleDeviceID(ctx, host.UUID, googleConditionalAccessCustomerID(ac.Integrations.GoogleConditionalAccess))
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host google device id")
		}
		googleDeviceID = &id
	}

	customHostVitals, err := svc.ds.GetHostCustomHostVitals(ctx, host.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get custom host vitals for host")
	}

	osUpdateMinVersion, osUpdateDeadline, err := svc.getOSUpdateForHostDetails(ctx, host, ac)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get os update for host details")
	}

	var patchDeadlineAt *time.Time
	if host.Platform == "darwin" {
		patchDeadlineAt, err = svc.ds.GetHostPatchDeadlineAt(ctx, host.ID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host patch deadline")
		}
	}

	// LastMDMCheckedInAt lives on Host so it's also available to the list-hosts
	// loader; the details service overwrites the (potentially nil) value from
	// the list-load with the fresh nano_enrollments read done above.
	host.LastMDMCheckedInAt = mdmLastCheckedIn

	return &fleet.HostDetail{
		Host:                          *host,
		Labels:                        labels,
		Batteries:                     &bats,
		MaintenanceWindow:             nextMw,
		CustomHostVitals:              customHostVitals,
		LastMDMEnrolledAt:             mdmLastEnrollment,
		LastMDMEnrollmentType:         mdmEnrollmentType,
		MDMEnrollmentHardwareAttested: mdmHardwareAttested,
		ConditionalAccessBypassed:     conditionalAccessBypassed,
		GoogleDeviceID:                googleDeviceID,
		OSUpdateMinimumVersion:        osUpdateMinVersion,
		OSUpdateDeadline:              osUpdateDeadline,
		PatchDeadlineAt:               patchDeadlineAt,
	}, nil
}

// getOSUpdateForHostDetails returns the minimum OS version and deadline for a host.
// If OS updates is not configured it returns nil
// if OS updates enforces latest we return the target version and deadline from the host's os_update_host record and "Pending" if the target version is not calculated
// if OS updates does not enforce latest we return the minimum version and deadline from the config which is constants
func (svc *Service) getOSUpdateForHostDetails(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) (*string, *string, error) {
	// Only Apple platforms have OS update settings here, so skip the (possibly
	// team-scoped) config lookup entirely for everything else.
	if !fleet.IsApplePlatform(host.Platform) {
		return nil, nil, nil
	}

	mdmSettings := appConfig.MDM
	if host.TeamID != nil {
		team, err := svc.ds.TeamLite(ctx, *host.TeamID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get team for host")
		}
		mdmSettings = fleet.MDM{
			MacOSUpdates:  team.Config.MDM.MacOSUpdates,
			IOSUpdates:    team.Config.MDM.IOSUpdates,
			IPadOSUpdates: team.Config.MDM.IPadOSUpdates,
			TvOSUpdates:   team.Config.MDM.TvOSUpdates,
		}
	}

	var relevantOSUpdates fleet.AppleOSUpdateSettings
	switch host.Platform {
	case "darwin":
		relevantOSUpdates = mdmSettings.MacOSUpdates
	case "ios":
		relevantOSUpdates = mdmSettings.IOSUpdates
	case "ipados":
		relevantOSUpdates = mdmSettings.IPadOSUpdates
	case "tvos":
		relevantOSUpdates = mdmSettings.TvOSUpdates
	}

	if !relevantOSUpdates.Configured() {
		return nil, nil, nil
	}

	if relevantOSUpdates.EnforcesLatestVersion() {
		osUpdateHost, err := svc.ds.GetAppleOSUpdateHostByUUID(ctx, host.UUID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get apple os update host by uuid")
		}

		if osUpdateHost != nil && osUpdateHost.TargetOSVersion != "" && osUpdateHost.TargetDeadline != nil {
			osUpdateMinVersion := &osUpdateHost.TargetOSVersion
			osUpdateDeadlineStr := osUpdateHost.TargetDeadline.Format(time.DateOnly)
			osUpdateDeadline := &osUpdateDeadlineStr
			return osUpdateMinVersion, osUpdateDeadline, nil
		}

		// The host has not yet computed its target deadline and version.
		pending := "Pending"
		return &pending, &pending, nil
	}

	// Extract from target and deadline from config.

	return &relevantOSUpdates.MinimumVersion.Value, &relevantOSUpdates.Deadline.Value, nil
}

// populateManagedLocalAccountStatus fills in host.MDM.OSSettings.ManagedLocalAccount.
func (svc *Service) populateManagedLocalAccountStatus(ctx context.Context, host *fleet.Host) error {
	acct, err := svc.ds.GetHostManagedLocalAccountStatus(ctx, host.UUID)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "get host managed local account status")
	}
	if acct != nil {
		host.MDM.OSSettings.ManagedLocalAccount = *acct
	}
	return nil
}

////////////////////////////////////////////////////////////////////////////////
// Get Host Query Report
////////////////////////////////////////////////////////////////////////////////

type getHostQueryReportRequest struct {
	Identifier string `url:"id"`
	QueryID    uint   `url:"report_id"`
}

type getHostQueryReportResponse struct {
	QueryID       uint                          `json:"report_id"`
	HostID        uint                          `json:"host_id"`
	HostName      string                        `json:"host_name"`
	LastFetched   *time.Time                    `json:"last_fetched"`
	ReportClipped bool                          `json:"report_clipped"`
	Results       []fleet.HostQueryReportResult `json:"results"`
	Err           error                         `json:"error,omitempty"`
}

func (r getHostQueryReportResponse) Error() error { return r.Err }

func getHostQueryReportEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostQueryReportRequest)
	// Need to return hostname in response even if there are no report results
	host, hostID, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.Host, error) {
		return svc.GetHostLite(ctx, hostID)
	})
	if err != nil {
		return getHostQueryReportResponse{Err: err}, nil
	}

	reportResults, lastFetched, err := svc.GetHostQueryReportResults(ctx, hostID, req.QueryID)
	if err != nil {
		return getHostQueryReportResponse{Err: err}, nil
	}

	isClipped, err := svc.QueryReportIsClipped(ctx, req.QueryID)
	if err != nil {
		return getHostQueryReportResponse{Err: err}, nil
	}

	return getHostQueryReportResponse{
		QueryID:       req.QueryID,
		HostID:        host.ID,
		HostName:      host.DisplayName(),
		LastFetched:   lastFetched,
		ReportClipped: isClipped,
		Results:       reportResults,
	}, nil
}

func (svc *Service) GetHostQueryReportResults(ctx context.Context, hostID uint, queryID uint) ([]fleet.HostQueryReportResult, *time.Time, error) {
	query, err := svc.ds.Query(ctx, queryID)
	if err != nil {
		setAuthCheckedOnPreAuthErr(ctx)
		return nil, nil, ctxerr.Wrap(ctx, err, "get query from datastore")
	}
	if err := svc.authz.Authorize(ctx, query, fleet.ActionRead); err != nil {
		return nil, nil, err
	}

	rows, err := svc.ds.QueryResultRowsForHost(ctx, queryID, hostID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get query result rows for host")
	}

	if len(rows) == 0 {
		return []fleet.HostQueryReportResult{}, nil, nil
	}

	var lastFetched *time.Time
	result := make([]fleet.HostQueryReportResult, 0, len(rows))
	for _, row := range rows {
		fetched := row.LastFetched // copy to avoid loop reuse issue
		lastFetched = &fetched     // need to return value even if data is nil

		if row.Data != nil {
			columns := map[string]string{}
			if err := json.Unmarshal(*row.Data, &columns); err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "unmarshal query result row data")
			}
			result = append(result, fleet.HostQueryReportResult{Columns: columns})
		}
	}

	return result, lastFetched, nil
}

////////////////////////////////////////////////////////////////////////////////
// List Host Reports
////////////////////////////////////////////////////////////////////////////////

type listHostReportsRequest struct {
	Identifier  string            `url:"id"`
	ListOptions fleet.ListOptions `url:"list_options"`
	// IncludeReportsDontStoreResults if true, include reports that don't store results
	// (discard_data=1 AND logging_type != 'snapshot'). Defaults to false when omitted.
	IncludeReportsDontStoreResults *bool `query:"include_reports_dont_store_results,optional"`
}

type listHostReportsResponse struct {
	Reports []*fleet.HostReport       `json:"reports"`
	Count   int                       `json:"count"`
	Meta    *fleet.PaginationMetadata `json:"meta,omitempty"`
	Err     error                     `json:"error,omitempty"`
}

func (r listHostReportsResponse) Error() error { return r.Err }

func listHostReportsEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*listHostReportsRequest)

	var includeReportsDontStoreResults bool
	if req.IncludeReportsDontStoreResults != nil {
		includeReportsDontStoreResults = *req.IncludeReportsDontStoreResults
	}

	opts := fleet.ListHostReportsOptions{
		ListOptions:                    req.ListOptions,
		IncludeReportsDontStoreResults: includeReportsDontStoreResults,
	}

	var (
		count int
		meta  *fleet.PaginationMetadata
	)
	reports, _, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (reports []*fleet.HostReport, err error) {
		reports, count, meta, err = svc.ListHostReports(ctx, hostID, opts)
		return reports, err
	})
	if err != nil {
		return listHostReportsResponse{Err: err}, nil
	}

	return listHostReportsResponse{
		Reports: reports,
		Count:   count,
		Meta:    meta,
	}, nil
}

func (svc *Service) ListHostReports(
	ctx context.Context,
	hostID uint,
	opts fleet.ListHostReportsOptions,
) (
	[]*fleet.HostReport,
	int,
	*fleet.PaginationMetadata,
	error,
) {
	// Load host to get team ID and authorize.
	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		setAuthCheckedOnPreAuthErr(ctx)
		return nil, 0, nil, ctxerr.Wrap(ctx, err, "get host")
	}

	// Verify the caller can read this specific host.
	if err := svc.authz.Authorize(ctx, &fleet.Host{ID: host.ID, TeamID: host.TeamID}, fleet.ActionRead); err != nil {
		return nil, 0, nil, err
	}

	// Authorize against the host's team. Global queries (team_id IS NULL) are
	// intentionally visible to all users who can read queries in this context —
	// team-scoped users see global queries in addition to their own team's queries.
	if err := svc.authz.Authorize(ctx, &fleet.Query{TeamID: host.TeamID}, fleet.ActionRead); err != nil {
		return nil, 0, nil, err
	}

	// This end-point is always paginated; metadata is required for HasNextResults.
	opts.ListOptions.IncludeMetadata = true
	// Default page size for this endpoint is 50 (not the global default).
	if opts.ListOptions.PerPage == 0 {
		opts.ListOptions.PerPage = 50
	}
	// Validate the order key before it reaches the datastore allowlist, so that
	// invalid values produce a clear 400 Bad Request instead of an internal error.
	switch opts.ListOptions.OrderKey {
	case "", "name", "last_fetched":
		// valid
	default:
		return nil, 0, nil, fleet.NewInvalidArgumentError("order_key", "must be one of: name, last_fetched")
	}

	// Default: sort by newest results first. Applies only when the caller has
	// not specified an order key; explicit sorts (e.g. order_key=name) are
	// passed through unchanged.
	if opts.ListOptions.OrderKey == "" {
		opts.ListOptions.OrderKey = "last_fetched"
		opts.ListOptions.OrderDirection = fleet.OrderDescending
	}

	// labels_include_all is a premium-only feature only
	opts.ExcludeIncludeAllQueries = !license.IsPremium(ctx)

	reports, total, meta, err := svc.ds.ListHostReports(ctx, hostID, host.TeamID, fleet.PlatformFromHost(host.Platform), opts)
	if err != nil {
		return nil, 0, nil, ctxerr.Wrap(ctx, err, "list host reports from datastore")
	}

	if len(reports) > 0 {
		reportIDs := make([]uint, 0, len(reports))
		for _, r := range reports {
			reportIDs = append(reportIDs, r.ReportID)
		}
		clipped, err := svc.queryReportsClipped(ctx, reportIDs)
		if err != nil {
			return nil, 0, nil, err
		}
		for _, r := range reports {
			r.ReportClipped = clipped[r.ReportID]
		}
	}

	return reports, total, meta, nil
}

func (svc *Service) hostIDsAndNamesFromFilters(ctx context.Context, opt fleet.HostListOptions, lid *uint) ([]uint, []string, []*fleet.Host, error) {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, nil, nil, fleet.ErrNoContext
	}
	filter := fleet.TeamFilter{User: vc.User, IncludeObserver: true}

	// Load hosts, either from label if provided or from all hosts.
	var hosts []*fleet.Host
	var err error
	if lid != nil {
		hosts, err = svc.ds.ListHostsInLabel(ctx, filter, *lid, opt)
	} else {
		opt.DisableIssues = true // intentionally ignore failing policies
		hosts, err = svc.ds.ListHosts(ctx, filter, opt)
	}
	if err != nil {
		return nil, nil, nil, err
	}

	if len(hosts) == 0 {
		return nil, nil, nil, nil
	}

	hostIDs := make([]uint, 0, len(hosts))
	hostNames := make([]string, 0, len(hosts))
	for _, h := range hosts {
		hostIDs = append(hostIDs, h.ID)
		hostNames = append(hostNames, h.DisplayName())
	}
	return hostIDs, hostNames, hosts, nil
}

////////////////////////////////////////////////////////////////////////////////
// List Host Device Mappings
////////////////////////////////////////////////////////////////////////////////

type listHostDeviceMappingRequest struct {
	ID uint `url:"id"`
}

type listHostDeviceMappingResponse struct {
	HostID        uint                       `json:"host_id"`
	DeviceMapping []*fleet.HostDeviceMapping `json:"device_mapping"`
	Err           error                      `json:"error,omitempty"`
}

func (r listHostDeviceMappingResponse) Error() error { return r.Err }

// listHostDeviceMappingEndpoint returns the device mappings for a host.
//
// Deprecated: Emails are now included in host details endpoint /api/_version_/fleet/hosts/{id}
func listHostDeviceMappingEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*listHostDeviceMappingRequest)
	dms, err := svc.ListHostDeviceMapping(ctx, req.ID)
	if err != nil {
		return listHostDeviceMappingResponse{Err: err}, nil
	}
	return listHostDeviceMappingResponse{HostID: req.ID, DeviceMapping: dms}, nil
}

func (svc *Service) ListHostDeviceMapping(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
	if !svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) &&
		!svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL) {
		if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
			return nil, err
		}

		host, err := svc.ds.HostLite(ctx, id)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host")
		}

		// Authorize again with team loaded now that we have team_id
		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return nil, err
		}
	}

	return svc.ds.ListHostDeviceMapping(ctx, id)
}

////////////////////////////////////////////////////////////////////////////////
// Put Custom Host Device Mapping
////////////////////////////////////////////////////////////////////////////////

type putHostDeviceMappingRequest struct {
	ID     uint   `url:"id"`
	Email  string `json:"email"`
	Source string `json:"source,omitempty"`
}

type putHostDeviceMappingResponse struct {
	HostID        uint                       `json:"host_id"`
	DeviceMapping []*fleet.HostDeviceMapping `json:"device_mapping"`
	Err           error                      `json:"error,omitempty"`
}

func (r putHostDeviceMappingResponse) Error() error { return r.Err }

// putHostDeviceMappingEndpoint
func putHostDeviceMappingEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*putHostDeviceMappingRequest)

	var dms []*fleet.HostDeviceMapping
	var err error

	dms, err = svc.SetHostDeviceMapping(ctx, req.ID, req.Email, req.Source)
	if err != nil {
		return putHostDeviceMappingResponse{Err: err}, nil
	}
	return putHostDeviceMappingResponse{HostID: req.ID, DeviceMapping: dms}, nil
}

func (svc *Service) SetHostDeviceMapping(ctx context.Context, hostID uint, email string, source string) ([]*fleet.HostDeviceMapping, error) {
	isInstallerSource := svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnOrbitToken)
	if !isInstallerSource {
		if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
			return nil, err
		}

		host, err := svc.ds.HostLite(ctx, hostID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host")
		}

		// Authorize again with team loaded now that we have team_id
		if err := svc.authz.Authorize(ctx, host, fleet.ActionWrite); err != nil {
			return nil, err
		}
	}

	if source == "" {
		source = "custom"
	}

	if isInstallerSource {
		source = fleet.DeviceMappingCustomInstaller
	} else if source == "custom" {
		source = fleet.DeviceMappingCustomOverride
	}

	switch source {
	case fleet.DeviceMappingCustomOverride, fleet.DeviceMappingCustomInstaller:
		return svc.ds.SetOrUpdateCustomHostDeviceMapping(ctx, hostID, email, source)
	case fleet.DeviceMappingIDP:
		// This is a premium-only feature
		lic, err := svc.License(ctx)
		if err != nil {
			return nil, err
		}
		if lic == nil || !lic.IsPremium() {
			return nil, fleet.ErrMissingLicense
		}

		// Get host information for the activity
		host, err := svc.ds.HostLite(ctx, hostID)
		if err != nil {
			// error before update to avoid update without activity
			return nil, ctxerr.Wrap(ctx, err, "get host for activity")
		}

		// Check if the email has changed; if not, skip the email update
		// and activity log but still reconcile the SCIM mapping below
		// (it may be stale from a prior silent failure).
		emailChanged := true
		emails, err := svc.ds.GetHostEmails(ctx, host.UUID, fleet.DeviceMappingIDP)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host emails for idempotency check")
		}
		for _, e := range emails {
			if strings.EqualFold(e, email) {
				emailChanged = false
				break
			}
		}

		// Check if the user is a valid SCIM user to manage the join table. Looked up before the
		// update, which can resend profiles, so a lookup error doesn't leave them unlogged.
		scimUser, err := svc.ds.ScimUserByUserNameOrEmail(ctx, email, email)
		if err != nil && !fleet.IsNotFound(err) && err != sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, err, "find SCIM user by username or email")
		}
		scimUserFound := err == nil && scimUser != nil

		var resentCerts []fleet.ActivityTypeResentCertificate
		// Each step commits its resends, so they're logged even when a later step fails. Linking a SCIM user resends a
		// certificate that the new IdP username already resent.
		defer func() {
			seenCerts := make(map[[2]uint]struct{}, len(resentCerts))
			for _, cert := range resentCerts {
				key := [2]uint{cert.HostID, cert.CertificateTemplateID}
				if _, dup := seenCerts[key]; dup {
					continue
				}
				seenCerts[key] = struct{}{}
				if err := svc.NewActivity(ctx, nil, cert); err != nil {
					svc.logger.ErrorContext(ctx, "failed to create resent_certificate activity", "err", err)
				}
			}
		}()

		if emailChanged {
			// Store the IDP username for display (accept any value)
			// This will appear in the host details API under the idp_username field
			certs, err := svc.ds.SetOrUpdateIDPHostDeviceMapping(ctx, hostID, email)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "set IDP device mapping")
			}
			resentCerts = certs

			if err := svc.NewActivity(
				ctx,
				authz.UserFromContext(ctx),
				fleet.ActivityTypeEditedHostIdpData{
					HostID:          host.ID,
					HostDisplayName: host.DisplayName(),
					HostIdPUsername: email,
				},
			); err != nil {
				return nil, ctxerr.Wrap(ctx, err, "create updated host idp activity")
			}
		}

		if scimUserFound {
			// User exists in SCIM, create/update the mapping for additional attributes
			// This enables fields like idp_full_name, idp_groups, etc. to appear in the API
			certs, err := svc.ds.SetOrUpdateHostSCIMUserMapping(ctx, hostID, scimUser.ID)
			if err != nil {
				// Log the error but don't fail the request since the main IDP mapping succeeded
				svc.logger.DebugContext(ctx, "failed to set SCIM user mapping", "err", err)
			} else {
				resentCerts = append(resentCerts, certs...)
			}
		} else {
			// User doesn't exist in SCIM, remove any existing SCIM mapping for this host
			certs, err := svc.ds.DeleteHostSCIMUserMapping(ctx, hostID)
			if err != nil && !fleet.IsNotFound(err) {
				// Log the error but don't fail the request
				svc.logger.DebugContext(ctx, "failed to delete SCIM user mapping", "err", err)
			} else {
				resentCerts = append(resentCerts, certs...)
			}
		}

		// Return the updated device mappings including the IDP mapping
		return svc.ds.ListHostDeviceMapping(ctx, hostID)
	default:
		return nil, fleet.NewInvalidArgumentError("source", fmt.Sprintf("must be 'custom' or '%s'", fleet.DeviceMappingIDP))
	}
}

////////////////////////////////////////////////////////////////////////////////
// Delete Host IdP
////////////////////////////////////////////////////////////////////////////////

type deleteHostIDPRequest struct {
	HostID uint `url:"id"`
}

type deleteHostIDPResponse struct {
	Err error `json:"error,omitempty"`
}

func (r deleteHostIDPResponse) Error() error { return r.Err }
func (r deleteHostIDPResponse) Status() int  { return http.StatusNoContent }

func deleteHostIDPEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*deleteHostIDPRequest)
	if err := svc.DeleteHostIDP(ctx, req.HostID); err != nil {
		return deleteHostIDPResponse{Err: err}, nil
	}
	return deleteHostIDPResponse{}, nil
}

func (svc *Service) DeleteHostIDP(ctx context.Context, id uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return err
	}

	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host")
	}

	// Authorize again with team loaded now that we have team_id
	if err := svc.authz.Authorize(ctx, host, fleet.ActionWrite); err != nil {
		return err
	}

	lic, err := svc.License(ctx)
	if err != nil {
		return err
	}
	if lic == nil || !lic.IsPremium() {
		return fleet.ErrMissingLicense
	}

	// remove host device mapping and any SCIM mapping
	if err := svc.ds.DeleteHostIDP(ctx, id); err != nil {
		return ctxerr.Wrap(ctx, err, "delete host IdP and SCIM mappings")
	}

	if err := svc.NewActivity(
		ctx,
		authz.UserFromContext(ctx),
		fleet.ActivityTypeEditedHostIdpData{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
			HostIdPUsername: "",
		},
	); err != nil {
		return ctxerr.Wrap(ctx, err, "create deleted host idp activity")
	}

	return nil
}

////////////////////////////////////////////////////////////////////////////////
// Put Host Google Device ID
////////////////////////////////////////////////////////////////////////////////

type putHostGoogleDeviceIDRequest struct {
	ID             uint   `url:"id"`
	GoogleDeviceID string `json:"google_device_id"`
}

type putHostGoogleDeviceIDResponse struct {
	HostID         uint   `json:"host_id"`
	GoogleDeviceID string `json:"google_device_id"`
	Err            error  `json:"error,omitempty"`
}

func (r putHostGoogleDeviceIDResponse) Error() error { return r.Err }

func putHostGoogleDeviceIDEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*putHostGoogleDeviceIDRequest)
	if err := svc.SetHostGoogleDeviceID(ctx, req.ID, req.GoogleDeviceID); err != nil {
		return putHostGoogleDeviceIDResponse{Err: err}, nil
	}
	return putHostGoogleDeviceIDResponse{HostID: req.ID, GoogleDeviceID: req.GoogleDeviceID}, nil
}

func (svc *Service) SetHostGoogleDeviceID(ctx context.Context, hostID uint, googleDeviceID string) error {
	host, err := svc.authorizeHostGoogleDeviceID(ctx, hostID)
	if err != nil {
		return err
	}

	if !fleet.IsMobilePlatform(host.Platform) {
		return fleet.NewInvalidArgumentError("google_device_id", "Google device ID is only supported on iOS, iPadOS, and Android hosts.")
	}
	if host.UUID == "" {
		// The ID is stored by host UUID, which every host that hasn't enrolled would share.
		return fleet.NewInvalidArgumentError("google_device_id", "Google device ID can't be set on a host that hasn't enrolled.")
	}
	if googleDeviceID == "" {
		// Removing the ID lets another device register as this host, so it takes the explicit DELETE.
		return fleet.NewInvalidArgumentError("google_device_id", "Google device ID is required. To remove it, use the DELETE method.")
	}
	if strings.TrimSpace(googleDeviceID) != googleDeviceID {
		return fleet.NewInvalidArgumentError("google_device_id", "Google device ID can't start or end with whitespace.")
	}
	if utf8.RuneCountInString(googleDeviceID) > 255 {
		return fleet.NewInvalidArgumentError("google_device_id", "Google device ID must be 255 characters or less.")
	}

	// Fleet marks the device in Google, so the rules are the sign-in's.
	ctx = ctxdb.RequirePrimary(ctx, true)
	notConnected := fleet.NewInvalidArgumentError("google_device_id",
		"Google conditional access isn't connected. Connect it in Settings > Integrations > Conditional access.")
	active, err := svc.activeGoogleConditionalAccess(ctx)
	if err != nil {
		return err
	}
	if active == nil {
		return notConnected
	}
	customerID := active.settings.CustomerID
	eligible, err := svc.googleConditionalAccessEligible(ctx, host)
	if err != nil {
		return err
	}
	if !eligible {
		return fleet.NewInvalidArgumentError("google_device_id",
			"Google device ID is only supported on company-owned hosts (MDM status: On (automatic)).")
	}

	// The datastore decides again under a lock; this spares Google a call for a repeat
	// or a refused value.
	stored, err := svc.ds.GetHostGoogleDeviceID(ctx, host.UUID, customerID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host google device id")
	}
	if strings.EqualFold(stored, googleDeviceID) {
		return nil
	}
	refuseDifferent := func(conflict *fleet.HostGoogleDeviceIDConflictError) error {
		var userID uint
		if user := authz.UserFromContext(ctx); user != nil {
			userID = user.ID
		}
		svc.logger.WarnContext(ctx, "refused a different Google device ID for host",
			"host_id", host.ID, "user_id", userID,
			"stored_google_device_id", conflict.StoredID, "google_device_id", googleDeviceID)
		return ctxerr.Wrap(ctx, conflict, "set host google device id")
	}
	if stored != "" {
		// Refused here and not by the datastore, which would bind the new ID with no names
		// if the stored one were deleted before it looked.
		return refuseDifferent(&fleet.HostGoogleDeviceIDConflictError{StoredID: stored})
	}

	ci, err := svc.googleCloudIdentity(ctx, active)
	if err != nil {
		return err
	}
	if ci == nil {
		return notConnected
	}
	if err := svc.checkHostGoogleDevice(ctx, ci, host, googleDeviceID); err != nil {
		return err
	}
	names, err := listGoogleDeviceUserNames(ctx, ci, googleDeviceID)
	if err != nil {
		return err
	}
	changed, err := svc.ds.SetHostGoogleDeviceID(ctx, host.UUID, customerID, googleDeviceID, names)
	if conflict, ok := errors.AsType[*fleet.HostGoogleDeviceIDConflictError](err); ok {
		return refuseDifferent(conflict)
	}
	if conflict, ok := errors.AsType[*fleet.GoogleConditionalAccessDeviceUserConflictError](err); ok {
		svc.logger.WarnContext(ctx, "refused a google device with a user registered to another host",
			"host_id", host.ID, "device_user_name", conflict.Name)
		return fleet.NewInvalidArgumentError("google_device_id", "This Google device is already registered to another host.").
			WithStatus(http.StatusConflict)
	}
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set host google device id")
	}
	if !changed {
		return nil
	}
	return svc.finishGoogleDeviceRegistration(ctx, ci, host, names, authz.UserFromContext(ctx), fleet.ActivityTypeSetHostGoogleDeviceID{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
		GoogleDeviceID:  googleDeviceID,
	})
}

////////////////////////////////////////////////////////////////////////////////
// Delete Host Google Device ID
////////////////////////////////////////////////////////////////////////////////

type deleteHostGoogleDeviceIDRequest struct {
	ID uint `url:"id"`
}

type deleteHostGoogleDeviceIDResponse struct {
	Err error `json:"error,omitempty"`
}

func (r deleteHostGoogleDeviceIDResponse) Error() error { return r.Err }
func (r deleteHostGoogleDeviceIDResponse) Status() int  { return http.StatusNoContent }

func deleteHostGoogleDeviceIDEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*deleteHostGoogleDeviceIDRequest)
	if err := svc.DeleteHostGoogleDeviceID(ctx, req.ID); err != nil {
		return deleteHostGoogleDeviceIDResponse{Err: err}, nil
	}
	return deleteHostGoogleDeviceIDResponse{}, nil
}

func (svc *Service) DeleteHostGoogleDeviceID(ctx context.Context, hostID uint) error {
	host, err := svc.authorizeHostGoogleDeviceID(ctx, hostID)
	if err != nil {
		return err
	}

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get app config")
	}
	removed, err := svc.ds.GetHostGoogleDeviceID(ctxdb.RequirePrimary(ctx, true), host.UUID,
		googleConditionalAccessCustomerID(appConfig.Integrations.GoogleConditionalAccess))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host google device id")
	}
	if removed == "" {
		return nil
	}
	// Deleting only the value read above keeps the activity accurate if a concurrent request changes it.
	deleted, err := svc.ds.DeleteHostGoogleDeviceID(ctx, host.UUID, removed)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete host google device id")
	}
	if !deleted {
		return nil
	}
	// Same as when setting it: a retry finds nothing to delete, so the error keeps the trail.
	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), fleet.ActivityTypeDeletedHostGoogleDeviceID{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
		GoogleDeviceID:  removed,
	}); err != nil {
		return ctxerr.Wrapf(ctx, err, "create activity for deleting host %d google device id %q", host.ID, removed)
	}
	return nil
}

func (svc *Service) authorizeHostGoogleDeviceID(ctx context.Context, hostID uint) (*fleet.Host, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host")
	}

	// Authorize again with team loaded now that we have team_id
	if err := svc.authz.Authorize(ctx, host, fleet.ActionWrite); err != nil {
		return nil, err
	}

	lic, err := svc.License(ctx)
	if err != nil {
		return nil, err
	}
	if lic == nil || !lic.IsPremium() {
		return nil, fleet.ErrMissingLicense
	}
	return host, nil
}

////////////////////////////////////////////////////////////////////////////////
// Get host DEP assignment
////////////////////////////////////////////////////////////////////////////////

type getHostDEPAssignmentRequest struct {
	ID uint `url:"id"`
}

type getHostDEPAssignmentResponse struct {
	ID                uint                     `json:"id"`
	HostDEPAssignment *fleet.HostDEPAssignment `json:"host_dep_assignment"`
	DEPDevice         *godep.DeviceDetails     `json:"dep_device"`
	DEPDeviceError    *string                  `json:"dep_device_error"`
	Err               error                    `json:"error,omitempty"`
}

func (r getHostDEPAssignmentResponse) Error() error { return r.Err }

func getHostDEPAssignmentEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostDEPAssignmentRequest)
	depAssignment, depDevice, depError, err := svc.GetHostDEPAssignmentDetails(ctx, req.ID)
	if err != nil {
		return getHostDEPAssignmentResponse{Err: err}, nil
	}

	var depErrorMessage *string
	if depError != "" {
		msg := depError.Message()
		depErrorMessage = &msg
	}

	return getHostDEPAssignmentResponse{
		ID:                req.ID,
		HostDEPAssignment: depAssignment,
		DEPDevice:         depDevice,
		DEPDeviceError:    depErrorMessage,
	}, nil
}

func (svc *Service) GetHostDEPAssignmentDetails(ctx context.Context, hostID uint) (*fleet.HostDEPAssignment, *godep.DeviceDetails, fleet.DEPDeviceErrorType, error) {
	// Load the host first so we can do a team-aware authorization check,
	// mirroring what GET /hosts/:id does.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, nil, "", err
	}

	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err, "get host for dep assignment")
	}

	if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
		return nil, nil, "", err
	}

	// Fetch Fleet's DEP assignment record. A not-found error means the host is
	// not a DEP host; return all nils so the response contains JSON nulls.
	depAssignment, err := svc.ds.GetHostDEPAssignment(ctx, hostID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil, nil, "", nil
		}
		return nil, nil, "", ctxerr.Wrap(ctx, err, "get host dep assignment")
	}

	// Deleting an ABM token nulls abm_token_id but leaves the assignment, so
	// there's nothing to ask Apple about: treat the host as not a DEP host.
	if depAssignment.ABMTokenID == nil {
		return nil, nil, "", nil
	}

	abmToken, err := svc.ds.GetABMTokenByID(ctx, *depAssignment.ABMTokenID)
	if err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err, "get ABM token for dep assignment")
	}

	// If Apple MDM is not configured (e.g. free tier), depStorage will be nil
	// and NewDEPClient would panic. Return what we have from Fleet's DB.
	if svc.depStorage == nil {
		return depAssignment, nil, "", nil
	}

	// Call Apple's "Get Device Details" API. Per the issue spec: on error, log
	// and classify the error via dep_error rather than surfacing it to the
	// caller.
	depClient := apple_mdm.NewDEPClient(svc.depStorage, svc.ds, svc.logger)
	depDevice, err := depClient.GetDeviceDetails(ctx, abmToken.OrganizationName, host.HardwareSerial)
	if err != nil {
		svc.logger.ErrorContext(
			ctx, "get DEP device details from ABM",
			"host_id", hostID,
			"org_name", abmToken.OrganizationName,
			"err", err,
		)
		return depAssignment, nil, apple_mdm.ClassifyDEPDeviceError(err), nil
	}

	if depDevice == nil {
		return depAssignment, nil, fleet.DEPDeviceErrorNotFound, nil
	}
	status := godep.DeviceStatus(depDevice.ResponseStatus)
	if depDevice.SerialNumber == "" ||
		status == godep.DeviceStatusNotAccessible || status == godep.DeviceStatusFailed {
		return depAssignment, nil, fleet.DEPDeviceErrorNotFound, nil
	}

	return depAssignment, depDevice, "", nil
}

////////////////////////////////////////////////////////////////////////////////
// Get host device URL (end-user "My device" page link)
////////////////////////////////////////////////////////////////////////////////

type getHostDeviceURLRequest struct {
	ID uint `url:"id"`
}

type getHostDeviceURLResponse struct {
	HostID    uint   `json:"host_id"`
	DeviceURL string `json:"device_url"`
	Err       error  `json:"error,omitempty"`
}

func (r getHostDeviceURLResponse) Error() error { return r.Err }

func getHostDeviceURLEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostDeviceURLRequest)
	url, err := svc.HostDeviceURL(ctx, req.ID)
	if err != nil {
		return getHostDeviceURLResponse{Err: err}, nil
	}
	return getHostDeviceURLResponse{HostID: req.ID, DeviceURL: url}, nil
}

// hostDeviceAuthTokenTTL mirrors the TTL applied by LoadHostByDeviceAuthToken
// (server/service/devices.go) — any change there should match here so the
// generated link's lifetime stays consistent with the validator's window.
const hostDeviceAuthTokenTTL = time.Hour

// HostDeviceURL returns the "My device" page URL for the given host. The
// returned URL is guaranteed to be valid for the full TTL window:
//   - If the host already has a fresh token (within TTL), it's reused as-is
//     so any link the end user is already holding keeps working.
//   - If the host's token is expired or no row exists yet, Fleet generates
//     a fresh token and upserts it via SetOrUpdateDeviceAuthToken. That
//     helper's expiry-aware previous_token logic immediately invalidates
//     stale links while still tolerating a concurrent orbit check-in
//     during the brief transition window.
//
// Rejects iOS and iPadOS hosts up front because device-token authentication
// is unsupported on those platforms (AuthenticateDevice errors with
// "must use certificate authentication"), so an admin-issued URL could
// never load anyway.
//
// Every successful call also emits an ActivityTypeRetrievedHostMyDeviceURL
// admin activity so the audit trail records who minted the credential.
//
// The URL is effectively a credential to act as the device's end user, so
// access is restricted to global admins regardless of team-scoped
// permissions.
func (svc *Service) HostDeviceURL(ctx context.Context, hostID uint) (string, error) {
	// First-pass authz so the middleware is satisfied; we apply a stricter
	// global-admin check below.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return "", err
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return "", fleet.ErrNoContext
	}
	if vc.User == nil || vc.User.GlobalRole == nil || *vc.User.GlobalRole != fleet.RoleAdmin {
		return "", fleet.NewPermissionError("only global admins can retrieve a host's device URL")
	}

	// Confirm the host exists; 404 cleanly if not.
	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get host for device url")
	}

	// Android, ChromeOS and tvOS have no My device page, so a URL for them would
	// only lead to an error. "CrOS" is the legacy ChromeOS platform value.
	switch host.Platform {
	case "android", "chrome", "CrOS", "tvos":
		return "", &fleet.BadRequestError{Message: fleet.MyDeviceURLUnsupportedPlatformMessage}
	}

	// iOS and iPadOS don't run Fleet Desktop and have no device auth token;
	// they reach the My device page by host UUID instead, landing on the
	// self-service tab. Same URL as the Web Clip profile in
	// docs/solutions/ios-ipados.
	if host.Platform == "ios" || host.Platform == "ipados" {
		// Hosts assigned in Apple Business but not yet enrolled have no UUID.
		if host.UUID == "" {
			return "", &fleet.BadRequestError{Message: fleet.MyDeviceURLNotEnrolledMessage}
		}
		ac, err := svc.ds.AppConfig(ctx)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "get app config for server url")
		}
		if err := svc.NewActivity(
			ctx,
			vc.User,
			fleet.ActivityTypeRetrievedHostMyDeviceURL{
				HostID:          host.ID,
				HostDisplayName: host.DisplayName(),
			},
		); err != nil {
			return "", ctxerr.Wrap(ctx, err, "create activity for retrieved host my device url")
		}
		base := strings.TrimRight(ac.ServerSettings.ServerURL, "/")
		return fmt.Sprintf("%s/device/%s/self-service", base, host.UUID), nil
	}

	// Reuse the existing token if it's still within the TTL — saves us from
	// invalidating a link a user may already be holding.
	token, err := svc.ds.GetDeviceAuthTokenIfFresh(ctx, host.ID, hostDeviceAuthTokenTTL)
	switch {
	case err == nil:
		// fresh token in hand
	case fleet.IsNotFound(err):
		// No token row, or existing token is expired. Generate a new one
		// and upsert via the same helper orbit uses on its check-in. The
		// host_device_auth.token column is UNIQUE — defend against the
		// (vanishingly rare) random collision by checking for an existing
		// row with the same token on a different host before upserting.
		token, err = svc.mintHostDeviceAuthToken(ctx, host.ID)
		if err != nil {
			return "", err
		}
	default:
		return "", ctxerr.Wrap(ctx, err, "check fresh device auth token")
	}

	ac, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get app config for server url")
	}

	if err := svc.NewActivity(
		ctx,
		vc.User,
		fleet.ActivityTypeRetrievedHostMyDeviceURL{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		},
	); err != nil {
		return "", ctxerr.Wrap(ctx, err, "create activity for retrieved host my device url")
	}

	base := strings.TrimRight(ac.ServerSettings.ServerURL, "/")
	return fmt.Sprintf("%s/device/%s", base, token), nil
}

// mintHostDeviceAuthToken generates a fresh URL-safe random token, defends
// against a token-uniqueness collision with another host (astronomically
// unlikely given the entropy but cheap to check), and upserts via
// SetOrUpdateDeviceAuthToken — the same helper orbit calls — so the
// previous_token transition-window semantics behave consistently with the
// agent path.
func (svc *Service) mintHostDeviceAuthToken(ctx context.Context, hostID uint) (string, error) {
	// Two attempts is enough headroom: 24 random bytes is 192 bits of
	// entropy, so a collision on the first try implies a second one is
	// astronomically improbable.
	const maxAttempts = 2
	for range maxAttempts {
		newToken, err := server.GenerateRandomURLSafeText(24)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "generate new device auth token")
		}

		// Pre-check: does this token already belong to a different host?
		// host_device_auth.token is UNIQUE, so an upsert that hits another
		// host's row would silently mangle that row (ON DUPLICATE KEY
		// UPDATE suppresses the duplicate-key error). Use the TTL-agnostic
		// lookup here — an expired-but-present row still trips the unique
		// constraint on insert.
		ownerHostID, lookupErr := svc.ds.HostIDByDeviceAuthToken(ctx, newToken)
		switch {
		case lookupErr == nil && ownerHostID != hostID:
			// Collision with a different host — retry.
			continue
		case lookupErr != nil && !fleet.IsNotFound(lookupErr):
			return "", ctxerr.Wrap(ctx, lookupErr, "check device auth token collision")
		}

		if err := svc.ds.SetOrUpdateDeviceAuthToken(ctx, hostID, newToken); err != nil {
			return "", ctxerr.Wrap(ctx, err, "set device auth token")
		}
		return newToken, nil
	}
	return "", ctxerr.New(ctx, "exhausted device auth token generation retries")
}

////////////////////////////////////////////////////////////////////////////////
// MDM
////////////////////////////////////////////////////////////////////////////////

type getHostMDMRequest struct {
	Identifier string `url:"id"`
}

type getHostMDMResponse struct {
	*fleet.HostMDM
	Err error `json:"error,omitempty"`
}

func (r getHostMDMResponse) Error() error { return r.Err }

func getHostMDM(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostMDMRequest)
	mdm, _, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.HostMDM, error) {
		return svc.MDMData(ctx, hostID)
	})
	if err != nil {
		return getHostMDMResponse{Err: err}, nil
	}
	return getHostMDMResponse{HostMDM: mdm}, nil
}

type getHostMDMSummaryResponse struct {
	fleet.AggregatedMDMData
	Err error `json:"error,omitempty"`
}

type getHostMDMSummaryRequest struct {
	TeamID   *uint  `query:"fleet_id,optional"`
	Platform string `query:"platform,optional"`
}

func (r getHostMDMSummaryResponse) Error() error { return r.Err }

func getHostMDMSummary(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostMDMSummaryRequest)
	resp := getHostMDMSummaryResponse{}
	var err error

	resp.AggregatedMDMData, err = svc.AggregatedMDMData(ctx, req.TeamID, req.Platform)
	if err != nil {
		return getHostMDMSummaryResponse{Err: err}, nil
	}
	return resp, nil
}

////////////////////////////////////////////////////////////////////////////////
// Macadmins
////////////////////////////////////////////////////////////////////////////////

type getMacadminsDataRequest struct {
	Identifier string `url:"id"`
}

type getMacadminsDataResponse struct {
	Err       error                `json:"error,omitempty"`
	Macadmins *fleet.MacadminsData `json:"macadmins"`
}

func (r getMacadminsDataResponse) Error() error { return r.Err }

func getMacadminsDataEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getMacadminsDataRequest)
	data, _, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.MacadminsData, error) {
		return svc.MacadminsData(ctx, hostID)
	})
	if err != nil {
		return getMacadminsDataResponse{Err: err}, nil
	}
	return getMacadminsDataResponse{Macadmins: data}, nil
}

func (svc *Service) MacadminsData(ctx context.Context, id uint) (*fleet.MacadminsData, error) {
	// iOS/iPadOS devices don't have macadmins data (Munki, etc.), return nil early.
	if svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL) {
		return nil, nil
	}

	if !svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) {
		if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
			return nil, err
		}

		host, err := svc.ds.HostLite(ctx, id)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "find host for macadmins")
		}

		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return nil, err
		}
	}

	var munkiInfo *fleet.HostMunkiInfo
	switch version, err := svc.ds.GetHostMunkiVersion(ctx, id); {
	case err != nil && !fleet.IsNotFound(err):
		return nil, err
	case err == nil:
		munkiInfo = &fleet.HostMunkiInfo{Version: version}
	}

	var mdm *fleet.HostMDM
	switch hmdm, err := svc.ds.GetHostMDM(ctx, id); {
	case err != nil && !fleet.IsNotFound(err):
		return nil, err
	case err == nil:
		mdm = hmdm
	}

	var munkiIssues []*fleet.HostMunkiIssue
	issues, err := svc.ds.GetHostMunkiIssues(ctx, id)
	if err != nil {
		return nil, err
	}
	munkiIssues = issues

	if munkiInfo == nil && mdm == nil && len(munkiIssues) == 0 {
		return nil, nil
	}

	data := &fleet.MacadminsData{
		Munki:       munkiInfo,
		MDM:         mdm,
		MunkiIssues: munkiIssues,
	}

	return data, nil
}

////////////////////////////////////////////////////////////////////////////////
// Aggregated Macadmins
////////////////////////////////////////////////////////////////////////////////

type getAggregatedMacadminsDataRequest struct {
	TeamID *uint `query:"fleet_id,optional"`
}

type getAggregatedMacadminsDataResponse struct {
	Err       error                          `json:"error,omitempty"`
	Macadmins *fleet.AggregatedMacadminsData `json:"macadmins"`
}

func (r getAggregatedMacadminsDataResponse) Error() error { return r.Err }

func getAggregatedMacadminsDataEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getAggregatedMacadminsDataRequest)
	data, err := svc.AggregatedMacadminsData(ctx, req.TeamID)
	if err != nil {
		return getAggregatedMacadminsDataResponse{Err: err}, nil
	}
	return getAggregatedMacadminsDataResponse{Macadmins: data}, nil
}

func (svc *Service) AggregatedMacadminsData(ctx context.Context, teamID *uint) (*fleet.AggregatedMacadminsData, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{TeamID: teamID}, fleet.ActionList); err != nil {
		return nil, err
	}

	if teamID != nil {
		_, err := svc.ds.TeamLite(ctx, *teamID) // TODO see if we can use TeamExists here
		if err != nil {
			return nil, err
		}
	}

	agg := &fleet.AggregatedMacadminsData{}

	versions, munkiUpdatedAt, err := svc.ds.AggregatedMunkiVersion(ctx, teamID)
	if err != nil {
		return nil, err
	}
	agg.MunkiVersions = versions

	issues, munkiIssUpdatedAt, err := svc.ds.AggregatedMunkiIssues(ctx, teamID)
	if err != nil {
		return nil, err
	}
	agg.MunkiIssues = issues

	var mdmUpdatedAt, mdmSolutionsUpdatedAt time.Time
	agg.MDMStatus, mdmUpdatedAt, err = svc.ds.AggregatedMDMStatus(ctx, teamID, "darwin")
	if err != nil {
		return nil, err
	}
	agg.MDMSolutions, mdmSolutionsUpdatedAt, err = svc.ds.AggregatedMDMSolutions(ctx, teamID, "darwin")
	if err != nil {
		return nil, err
	}
	agg.CountsUpdatedAt = munkiUpdatedAt
	if munkiIssUpdatedAt.After(agg.CountsUpdatedAt) {
		agg.CountsUpdatedAt = munkiIssUpdatedAt
	}
	if mdmUpdatedAt.After(agg.CountsUpdatedAt) {
		agg.CountsUpdatedAt = mdmUpdatedAt
	}
	if mdmSolutionsUpdatedAt.After(agg.CountsUpdatedAt) {
		agg.CountsUpdatedAt = mdmSolutionsUpdatedAt
	}

	return agg, nil
}

func (svc *Service) MDMData(ctx context.Context, id uint) (*fleet.HostMDM, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "find host for MDMData")
	}

	if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
		return nil, err
	}

	hmdm, err := svc.ds.GetHostMDM(ctx, id)
	switch {
	case err == nil:
		return hmdm, nil
	case fleet.IsNotFound(err):
		return nil, nil
	default:
		return nil, ctxerr.Wrap(ctx, err, "get host mdm")
	}
}

func (svc *Service) AggregatedMDMData(ctx context.Context, teamID *uint, platform string) (fleet.AggregatedMDMData, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{TeamID: teamID}, fleet.ActionList); err != nil {
		return fleet.AggregatedMDMData{}, err
	}

	mdmStatus, mdmStatusUpdatedAt, err := svc.ds.AggregatedMDMStatus(ctx, teamID, platform)
	if err != nil {
		return fleet.AggregatedMDMData{}, err
	}
	mdmSolutions, mdmSolutionsUpdatedAt, err := svc.ds.AggregatedMDMSolutions(ctx, teamID, platform)
	if err != nil {
		return fleet.AggregatedMDMData{}, err
	}

	countsUpdatedAt := mdmStatusUpdatedAt
	if mdmStatusUpdatedAt.Before(mdmSolutionsUpdatedAt) {
		countsUpdatedAt = mdmSolutionsUpdatedAt
	}

	return fleet.AggregatedMDMData{
		MDMStatus:       mdmStatus,
		MDMSolutions:    mdmSolutions,
		CountsUpdatedAt: countsUpdatedAt,
	}, nil
}

////////////////////////////////////////////////////////////////////////////////
// Hosts Report in CSV downloadable file
////////////////////////////////////////////////////////////////////////////////

type hostsReportRequest struct {
	Opts    fleet.HostListOptions `url:"host_options"`
	LabelID *uint                 `query:"label_id,optional"`
	Format  string                `query:"format"`
	Columns string                `query:"columns,optional"`
}

type hostsReportResponse struct {
	Columns []string              `json:"-"` // used to control the generated csv, see the HijackRender method
	Hosts   []*fleet.HostResponse `json:"-"` // they get rendered explicitly, in csv
	Err     error                 `json:"error,omitempty"`
}

func (r hostsReportResponse) Error() error { return r.Err }

func (r hostsReportResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	// post-process the Device Mappings for CSV rendering
	for _, h := range r.Hosts {
		if h.DeviceMapping != nil {
			// return the list of emails, comma-separated, as part of that single CSV field
			var dms []struct {
				Email string `json:"email"`
			}
			if err := json.Unmarshal(*h.DeviceMapping, &dms); err != nil {
				// log the error but keep going
				logging.WithErr(ctx, err)
				continue
			}

			var sb strings.Builder
			for i, dm := range dms {
				if i > 0 {
					sb.WriteString(",")
				}
				sb.WriteString(dm.Email)
			}
			h.CSVDeviceMapping = sb.String()
		}
	}

	out := &hostsReportCSVWriter{w: w, columns: r.Columns}
	if err := gocsv.MarshalCSV(r.Hosts, out); err != nil {
		logging.WithErr(ctx, err)
		// Once rows are streaming (e.g. the client went away mid-download) the 200 is already sent.
		if out.csv == nil {
			encodeError(ctx, ctxerr.New(ctx, "failed to generate CSV file"), w)
		}
	}
}

// hostsReportHeader is every report column, in gocsv's order, as gocsv derives it from the csv tags.
var hostsReportHeader = sync.OnceValues(func() ([]string, error) {
	header, err := gocsv.MarshalString([]*fleet.HostResponse{})
	if err != nil {
		return nil, err
	}
	return csv.NewReader(strings.NewReader(header)).Read()
})

// hostsReportCSVWriter receives every column gocsv marshals and writes only the requested ones, in
// order, straight to the response, instead of buffering the whole CSV and parsing it back.
type hostsReportCSVWriter struct {
	w       http.ResponseWriter
	columns []string
	csv     *csv.Writer
	pick    []int
	row     []string
}

func (cw *hostsReportCSVWriter) Write(record []string) error {
	if cw.csv == nil {
		pick, err := hostsReportColumnIndexes(record, cw.columns)
		if err != nil {
			return err
		}
		cw.pick, cw.row = pick, make([]string, len(pick))
		cw.w.Header().Add("Content-Disposition", fmt.Sprintf(`attachment; filename="Hosts %s.csv"`, time.Now().Format("2006-01-02")))
		cw.w.Header().Set("Content-Type", "text/csv")
		cw.w.Header().Set("X-Content-Type-Options", "nosniff")
		cw.w.WriteHeader(http.StatusOK)
		cw.csv = csv.NewWriter(cw.w)
	}
	for i, ix := range cw.pick {
		cell := record[ix]
		// The report used to be parsed back with encoding/csv, which turns CRLF inside a field into LF.
		if strings.Contains(cell, "\r\n") {
			cell = strings.ReplaceAll(cell, "\r\n", "\n")
		}
		cw.row[i] = sanitizeCSVFormula(cell)
	}
	return cw.csv.Write(cw.row)
}

func (cw *hostsReportCSVWriter) Flush() {
	if cw.csv != nil {
		cw.csv.Flush()
	}
}

func (cw *hostsReportCSVWriter) Error() error {
	if cw.csv == nil {
		return nil
	}
	return cw.csv.Error()
}

func hostsReportColumnIndexes(header, columns []string) ([]int, error) {
	byName := make(map[string]int, len(header))
	for i, name := range header {
		byName[name] = i
	}
	if len(columns) == 0 {
		recs := [][]string{slices.Clone(header)}
		applyCSVColumnPlacements(recs)
		columns = recs[0]
	}
	pick := make([]int, 0, len(columns))
	for _, col := range columns {
		ix, ok := byName[col]
		if !ok {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("invalid column name: %q", col)}
		}
		pick = append(pick, ix)
	}
	return pick, nil
}

// sanitizeCSVFormula neutralizes values that spreadsheet applications would
// interpret as a formula (or as a DDE payload) when an exported CSV file is
// opened, by prefixing them with a single quote so the cell is treated as text.
func sanitizeCSVFormula(val string) string {
	// Clients may trim the cell before parsing it, so the formula character is
	// not necessarily the first byte.
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return val
	}

	if !strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return val
	}

	// Signed numbers are not formulas, so leave them alone to keep numeric
	// columns machine-readable.
	if _, err := strconv.ParseFloat(trimmed, 64); err == nil {
		return val
	}

	return "'" + val
}

// csvColumnPlacements forces the ordering of columns in the full (unfiltered)
// hosts report CSV. gocsv appends HostResponse fields after all Host columns,
// so columns whose documented position is elsewhere must be moved explicitly.
// The filtered path already emits columns in the requested order.
var csvColumnPlacements = []struct{ col, after string }{
	{"hardware_marketing_name", "hardware_model"},
}

func applyCSVColumnPlacements(recs [][]string) {
	for _, p := range csvColumnPlacements {
		reorderCSVColumnAfter(recs, p.col, p.after)
	}
}

// reorderCSVColumnAfter moves the column named col so that it immediately
// follows the column named afterCol in every record (header + rows). It is a
// no-op if either column is missing.
func reorderCSVColumnAfter(recs [][]string, col, afterCol string) {
	if len(recs) == 0 {
		return
	}

	from, after := -1, -1
	for i, hdr := range recs[0] {
		switch hdr {
		case col:
			from = i
		case afterCol:
			after = i
		}
	}
	if from < 0 || after < 0 || from == after {
		return
	}

	// Build the new column index order with `from` placed right after `after`.
	order := make([]int, 0, len(recs[0]))
	for i := range recs[0] {
		if i == from {
			continue
		}
		order = append(order, i)
		if i == after {
			order = append(order, from)
		}
	}

	for r, rec := range recs {
		newRec := make([]string, len(order))
		for j, idx := range order {
			if idx < len(rec) {
				newRec[j] = rec[idx]
			}
		}
		recs[r] = newRec
	}
}

func hostsReportEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*hostsReportRequest)

	// for now, only csv format is allowed
	if req.Format != "csv" {
		// prevent returning an "unauthorized" error, we want that specific error
		if az, ok := authzctx.FromContext(ctx); ok {
			az.SetChecked()
		}
		err := ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("format", "unsupported or unspecified report format").
			WithStatus(http.StatusUnsupportedMediaType))
		return hostsReportResponse{Err: err}, nil
	}

	req.Opts.AdditionalFilters = nil
	req.Opts.Page = 0
	req.Opts.PerPage = 0 // explicitly disable any limit, we want all matching hosts
	req.Opts.After = ""
	req.Opts.DeviceMapping = false
	req.Opts.PopulateEndUsers = false

	rawCols := strings.Split(req.Columns, ",")
	var cols []string
	for _, rawCol := range rawCols {
		if rawCol = strings.TrimSpace(rawCol); rawCol != "" {
			cols = append(cols, rawCol)
			if rawCol == "device_mapping" {
				req.Opts.DeviceMapping = true
			}
		}
	}
	if len(cols) == 0 {
		// enable device_mapping retrieval, as no column means all columns
		req.Opts.DeviceMapping = true
	}
	header, err := hostsReportHeader()
	if err != nil {
		return hostsReportResponse{Err: ctxerr.Wrap(ctx, err, "hosts report columns")}, nil
	}
	if _, err := hostsReportColumnIndexes(header, cols); err != nil {
		if az, ok := authzctx.FromContext(ctx); ok {
			az.SetChecked()
		}
		return hostsReportResponse{Err: ctxerr.Wrap(ctx, err)}, nil
	}
	req.Opts.SelectFields = fleet.HostCSVColumnFields(cols)

	var hosts []*fleet.Host

	if req.LabelID == nil {
		hosts, err = svc.ListHosts(ctx, req.Opts)
	} else {
		hosts, err = svc.ListHostsInLabel(ctx, *req.LabelID, req.Opts)
	}
	if err != nil {
		return hostsReportResponse{Err: err}, nil
	}

	hostResps := make([]*fleet.HostResponse, len(hosts))
	for i, h := range hosts {
		hr := fleet.HostResponseForHost(ctx, svc, h)
		hostResps[i] = hr
	}
	return hostsReportResponse{Columns: cols, Hosts: hostResps}, nil
}

func (svc *Service) ListLabelsForHost(ctx context.Context, hostID uint) ([]*fleet.Label, error) {
	// require list hosts permission to view this information
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}
	return svc.ds.ListLabelsForHost(ctx, hostID)
}

type osVersionsRequest struct {
	fleet.ListOptions
	TeamID             *uint   `query:"fleet_id,optional"`
	Platform           *string `query:"platform,optional"`
	Name               *string `query:"os_name,optional"`
	Version            *string `query:"os_version,optional"`
	MaxVulnerabilities *int    `query:"max_vulnerabilities,optional"`
}

type osVersionsResponse struct {
	Meta            *fleet.PaginationMetadata `json:"meta,omitempty"`
	Count           int                       `json:"count"`
	CountsUpdatedAt *time.Time                `json:"counts_updated_at"`
	OSVersions      []fleet.OSVersion         `json:"os_versions"`
	Err             error                     `json:"error,omitempty"`
}

func (r osVersionsResponse) Error() error { return r.Err }

func osVersionsEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*osVersionsRequest)

	osVersions, count, metadata, err := svc.OSVersions(ctx, req.TeamID, req.Platform, req.Name, req.Version, req.ListOptions, false, req.MaxVulnerabilities)
	if err != nil {
		return &osVersionsResponse{Err: err}, nil
	}
	for i := range osVersions.OSVersions {
		osVersions.OSVersions[i].UseAPINames()
	}

	return &osVersionsResponse{
		CountsUpdatedAt: &osVersions.CountsUpdatedAt,
		OSVersions:      osVersions.OSVersions,
		Meta:            metadata,
		Count:           count,
	}, nil
}

func (svc *Service) OSVersions(
	ctx context.Context,
	teamID *uint,
	platform *string,
	name *string,
	version *string,
	opts fleet.ListOptions,
	includeCVSS bool,
	maxVulnerabilities *int,
) (*fleet.OSVersions, int, *fleet.PaginationMetadata, error) {
	var count int
	// Input validation
	if maxVulnerabilities != nil && *maxVulnerabilities < 0 {
		svc.authz.SkipAuthorization(ctx)
		return nil, count, nil, fleet.NewInvalidArgumentError("max_vulnerabilities", "max_vulnerabilities cannot be negative")
	}

	if err := svc.authz.Authorize(ctx, &fleet.Host{TeamID: teamID}, fleet.ActionList); err != nil {
		return nil, count, nil, err
	}

	if platform != nil {
		switch *platform {
		case "darwin", "windows", "chrome", "ios", "ipados", "tvos", "android":
			// valid platform
		default:
			// "linux" matches every Linux operating system, and a Linux distribution's platform (e.g.
			// "ubuntu") only its own.
			if !fleet.IsLinux(*platform) {
				return nil, count, nil, fleet.NewInvalidArgumentError("platform", `Invalid platform: must be one of "darwin", "windows", "linux", "chrome", "ios", "ipados", "tvos", "android", or a Linux distribution's platform (e.g. "ubuntu").`)
			}
		}
	}

	if name != nil && version == nil {
		return nil, count, nil, &fleet.BadRequestError{Message: "Cannot specify os_name without os_version"}
	}

	if name == nil && version != nil {
		return nil, count, nil, &fleet.BadRequestError{Message: "Cannot specify os_version without os_name"}
	}

	if opts.OrderKey == "version" {
		if entry, ok := removednames.Find(removednames.KindSortKey, "order_key=version", ""); ok {
			return nil, count, nil, fleet.NewInvalidArgumentError("order_key", entry.Message())
		}
	}
	if opts.OrderKey != "" && opts.OrderKey != "hosts_count" && opts.OrderKey != "os_version" {
		return nil, count, nil, &fleet.BadRequestError{Message: "Invalid order key"}
	}

	// Default to 20 per page if no pagination is specified to avoid returning too many results
	// and slowing down the response time significantly.
	if opts.Page == 0 && opts.PerPage == 0 {
		opts.PerPage = 20
	}

	if teamID != nil {
		// This auth check ensures we return 403 if the user doesn't have access to the team
		if err := svc.authz.Authorize(ctx, &fleet.AuthzSoftwareInventory{TeamID: teamID}, fleet.ActionRead); err != nil {
			return nil, count, nil, err
		}
		if *teamID != 0 {
			exists, err := svc.ds.TeamExists(ctx, *teamID)
			if err != nil {
				return nil, count, nil, ctxerr.Wrap(ctx, err, "checking if team exists")
			} else if !exists {
				return nil, count, nil, fleet.NewInvalidArgumentError("fleet_id", fmt.Sprintf("fleet %d does not exist", *teamID)).
					WithStatus(http.StatusNotFound)
			}
		}
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, count, nil, fleet.ErrNoContext
	}

	// Load all OS versions (unpaged)
	osVersions, err := svc.ds.OSVersions(
		ctx, &fleet.TeamFilter{
			User:            vc.User,
			IncludeObserver: true,
			TeamID:          teamID,
		}, platform, name, version,
	)
	if err != nil && fleet.IsNotFound(err) {
		osVersions = &fleet.OSVersions{}
	} else if err != nil {
		return nil, count, nil, err
	}

	// Sort by version or hosts_count (default: hosts_count desc, to match previous behavior)
	switch opts.OrderKey {
	case "os_version":
		// Comparing versions across different platforms isn't meaningful
		// (e.g. macOS "26.6" vs. Windows "22H1" don't share a version
		// scheme), so group by platform first — the platform with the most
		// hosts leads — and only order by version within each platform
		// group. The direction toggle only flips the within-group version
		// order; platform group order is always most-hosts-first.
		//
		// compareOSVersions ties on versions it can't parse (e.g. two Arch
		// Linux "rolling" rows) and on genuinely equal versions, and two
		// platforms can tie on host total too, so OSVersionID (unique per
		// NameOnly/Version combination) is the final tiebreaker to keep
		// results deterministic across identical requests. sort.Slice is
		// unstable, which would otherwise let pagination return duplicate or
		// missing rows across requests within a tied group.
		platformHostTotals := make(map[string]int)
		for _, v := range osVersions.OSVersions {
			platformHostTotals[v.Platform] += v.HostsCount
		}
		versionAscending := opts.OrderDirection == fleet.OrderAscending

		sort.SliceStable(osVersions.OSVersions, func(i, j int) bool {
			a, b := osVersions.OSVersions[i], osVersions.OSVersions[j]

			if a.Platform != b.Platform {
				if platformHostTotals[a.Platform] != platformHostTotals[b.Platform] {
					return platformHostTotals[a.Platform] > platformHostTotals[b.Platform]
				}
				return a.Platform < b.Platform
			}

			if c := compareOSVersions(a.Version, b.Version); c != 0 {
				if versionAscending {
					return c < 0
				}
				return c > 0
			}
			return a.OSVersionID < b.OSVersionID
		})
	case "hosts_count":
		if opts.OrderDirection == fleet.OrderAscending {
			sort.Slice(osVersions.OSVersions, func(i, j int) bool {
				return osVersions.OSVersions[i].HostsCount < osVersions.OSVersions[j].HostsCount
			})
		} else {
			sort.Slice(osVersions.OSVersions, func(i, j int) bool {
				return osVersions.OSVersions[i].HostsCount > osVersions.OSVersions[j].HostsCount
			})
		}
	default:
		// No order key specified: default to hosts_count descending.
		sort.Slice(osVersions.OSVersions, func(i, j int) bool {
			return osVersions.OSVersions[i].HostsCount > osVersions.OSVersions[j].HostsCount
		})
	}

	filtered := filterOSVersions(osVersions.OSVersions, opts)

	// Total count BEFORE pagination but AFTER filtering.
	count = len(filtered)

	// Paginate first
	paged, meta := paginateOSVersions(filtered, opts)

	// Pull vulnerabilities ONLY for the paginated slice, as the full list slows
	// response times down significantly with many CVEs.
	if len(paged) == 0 {
		return &fleet.OSVersions{
			CountsUpdatedAt: osVersions.CountsUpdatedAt,
			OSVersions:      []fleet.OSVersion{},
		}, count, meta, nil
	}

	vulnsMap, err := svc.ds.ListVulnsByMultipleOSVersions(ctx, paged, includeCVSS, teamID, maxVulnerabilities)
	if err != nil {
		return nil, count, nil, ctxerr.Wrap(ctx, err, "list vulns by multiple os versions (paged)")
	}

	// Populate only the paginated entries
	for i := range paged {
		osV := &paged[i]

		if osV.Platform == "darwin" {
			osV.GeneratedCPEs = []string{
				fmt.Sprintf("cpe:2.3:o:apple:macos:%s:*:*:*:*:*:*:*", osV.Version),
				fmt.Sprintf("cpe:2.3:o:apple:mac_os_x:%s:*:*:*:*:*:*:*", osV.Version),
			}
		}

		osV.Vulnerabilities = make(fleet.Vulnerabilities, 0) // avoid null
		key := fmt.Sprintf("%s-%s", osV.NameOnly, osV.Version)
		if vulnData, ok := vulnsMap[key]; ok {
			osV.VulnerabilitiesCount = vulnData.Count
			for _, v := range vulnData.Vulnerabilities {
				v.DetailsLink = fmt.Sprintf("https://nvd.nist.gov/vuln/detail/%s", v.CVE)
				osV.Vulnerabilities = append(osV.Vulnerabilities, v)
			}
		}
	}

	// Return only the page, but with total count
	return &fleet.OSVersions{
		CountsUpdatedAt: osVersions.CountsUpdatedAt,
		OSVersions:      paged,
	}, count, meta, nil
}

var (
	numericVersionPattern       = regexp.MustCompile(`^\d+(\.\d+)*$`)
	windowsFeatureUpdatePattern = regexp.MustCompile(`^(\d{2})H([12])$`)
	ubuntuLTSSuffixPattern      = regexp.MustCompile(`(?i)\s+LTS$`)
)

// versionSegments returns the segments used to order a version string, and
// whether it could be parsed. Handles dot-separated numeric versions (e.g.
// "26.5.2", "10.0.26200.8875"), Windows feature-update codenames (e.g.
// "21H2", "23H1", ordered as [year, half]) — fleet.OSVersion's Version field
// documents both as valid ("e.g., '21H2', '20.4.0', or '12.5'") — and Ubuntu
// LTS releases (e.g. "22.04.9 LTS"), which osquery's os_version table
// reports with a literal " LTS" suffix that fleet.OSVersion.Version doesn't
// document but stores verbatim (Fleet's os_version detail query is `SELECT *
// FROM os_version`, with no Linux-specific cleanup). Other formats (e.g.
// Arch Linux's "rolling") aren't comparable this way. Segments are kept as
// digit strings rather than parsed to int, so a segment larger than int can
// hold still compares correctly instead of silently overflowing.
func versionSegments(version string) ([]string, bool) {
	version = ubuntuLTSSuffixPattern.ReplaceAllString(version, "")
	if numericVersionPattern.MatchString(version) {
		return strings.Split(version, "."), true
	}
	if m := windowsFeatureUpdatePattern.FindStringSubmatch(version); m != nil {
		return []string{m[1], m[2]}, true
	}
	return nil, false
}

// compareDigitStrings compares two non-negative integer strings of
// arbitrary length (e.g. a version segment too large for strconv.Atoi, like
// "9223372036854775808"). Strips leading zeros to get each string's
// significant digit count; more significant digits means a larger number,
// and equal-length digit strings sort correctly with a plain string compare.
func compareDigitStrings(a, b string) int {
	aSig := strings.TrimLeft(a, "0")
	bSig := strings.TrimLeft(b, "0")
	if len(aSig) != len(bSig) {
		return cmp.Compare(len(aSig), len(bSig))
	}
	return cmp.Compare(aSig, bSig)
}

// compareOSVersions compares version strings by numeric segment (e.g.
// "26.10" > "26.6", "10.0.26200.8875" > "10.0.9200.100"), for Windows
// feature-update codenames, by year and half (e.g. "22H1" > "21H2"), and for
// Ubuntu LTS releases, numerically after stripping the " LTS" suffix (see
// versionSegments) — so versions sort correctly instead of as plain strings.
// Versions that don't match any of these formats (e.g. Arch Linux's
// "rolling") aren't comparable this way, so they sort before comparable ones.
//
// This only ever sees fleet.OSVersion.Version values, which are usually one
// of the shapes versionSegments handles (other non-comparable formats like
// Arch Linux's "rolling" fall through to the !aOK/!bOK case above), so the
// whole string must match rather than a prefix. The frontend's
// compareOSVersionStrings (frontend/pages/DashboardPage/cards/OperatingSystems/OSTableConfig.tsx)
// implements the same comparison for the dashboard OS card's client-side
// sort — kept deliberately separate from the shared
// frontend/utilities/helpers.tsx compareVersions helper (used for messier,
// arbitrarily-suffixed software versions like "2.26.7_1"), since OS versions
// need codename support and only ever have the one specific, known suffix
// (Ubuntu's " LTS") rather than arbitrary ones. Keep the segment/codename/
// suffix comparison logic in sync between the Go and frontend implementations.
func compareOSVersions(a, b string) int {
	aSegments, aOK := versionSegments(a)
	bSegments, bOK := versionSegments(b)

	switch {
	case !aOK && !bOK:
		return 0
	case !aOK:
		return -1
	case !bOK:
		return 1
	}

	maxLen := max(len(aSegments), len(bSegments))

	for i := range maxLen {
		aPart, bPart := "0", "0"
		if i < len(aSegments) {
			aPart = aSegments[i]
		}
		if i < len(bSegments) {
			bPart = bSegments[i]
		}
		if c := compareDigitStrings(aPart, bPart); c != 0 {
			return c
		}
	}
	return 0
}

// filterOSVersions checks the MatchQuery and filters on the platform name.
// MatchQuery can be a comma-separated list of platform names.
func filterOSVersions(slice []fleet.OSVersion, opts fleet.ListOptions) []fleet.OSVersion {
	if opts.MatchQuery == "" {
		return slice
	}

	var filtered []fleet.OSVersion
	for _, osVersion := range slice {
		if strings.Contains(strings.ToLower(opts.MatchQuery), strings.ToLower(osVersion.Platform)) {
			filtered = append(filtered, osVersion)
		}
	}
	return filtered
}

func paginateOSVersions(slice []fleet.OSVersion, opts fleet.ListOptions) ([]fleet.OSVersion, *fleet.PaginationMetadata) {
	metaData := &fleet.PaginationMetadata{
		HasPreviousResults: opts.Page > 0,
	}

	if opts.PerPage == 0 {
		return slice, metaData
	}

	start := opts.Page * opts.PerPage
	if start >= uint(len(slice)) {
		return []fleet.OSVersion{}, metaData
	}

	end := start + opts.PerPage
	if end >= uint(len(slice)) {
		end = uint(len(slice))
	} else {
		metaData.HasNextResults = true
	}

	return slice[start:end], metaData
}

type getOSVersionRequest struct {
	ID                 uint  `url:"id"`
	TeamID             *uint `query:"fleet_id,optional"`
	MaxVulnerabilities *int  `query:"max_vulnerabilities,optional"`
}

type getOSVersionResponse struct {
	CountsUpdatedAt *time.Time       `json:"counts_updated_at"`
	OSVersion       *fleet.OSVersion `json:"os_version"`
	Err             error            `json:"error,omitempty"`
}

func (r getOSVersionResponse) Error() error { return r.Err }

func getOSVersionEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getOSVersionRequest)

	osVersion, updateTime, err := svc.OSVersion(ctx, req.ID, req.TeamID, false, req.MaxVulnerabilities)
	if err != nil {
		return getOSVersionResponse{Err: err}, nil
	}
	if osVersion == nil {
		osVersion = &fleet.OSVersion{}
	}
	osVersion.UseAPINames()

	return getOSVersionResponse{CountsUpdatedAt: updateTime, OSVersion: osVersion}, nil
}

func (svc *Service) OSVersion(ctx context.Context, osID uint, teamID *uint, includeCVSS bool, maxVulnerabilities *int) (*fleet.OSVersion, *time.Time, error) {
	// Input validation
	if maxVulnerabilities != nil && *maxVulnerabilities < 0 {
		svc.authz.SkipAuthorization(ctx)
		return nil, nil, fleet.NewInvalidArgumentError("max_vulnerabilities", "max_vulnerabilities cannot be negative")
	}

	if err := svc.authz.Authorize(ctx, &fleet.Host{TeamID: teamID}, fleet.ActionList); err != nil {
		return nil, nil, err
	}

	if teamID != nil && *teamID != 0 {
		// This auth check ensures we return 403 if the user doesn't have access to the team
		if err := svc.authz.Authorize(ctx, &fleet.AuthzSoftwareInventory{TeamID: teamID}, fleet.ActionRead); err != nil {
			return nil, nil, err
		}
		exists, err := svc.ds.TeamExists(ctx, *teamID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "checking if team exists")
		} else if !exists {
			return nil, nil, fleet.NewInvalidArgumentError("fleet_id", fmt.Sprintf("fleet %d does not exist", *teamID)).
				WithStatus(http.StatusNotFound)
		}
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, nil, fleet.ErrNoContext
	}
	osVersion, updateTime, err := svc.ds.OSVersion(
		ctx, osID, &fleet.TeamFilter{
			User:            vc.User,
			IncludeObserver: true,
			TeamID:          teamID,
		},
	)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get os version")
	}

	if osVersion != nil {
		if err = svc.populateOSVersionDetails(ctx, osVersion, includeCVSS, teamID, true, maxVulnerabilities); err != nil {
			return nil, nil, err
		}
	}

	return osVersion, updateTime, nil
}

// PopulateOSVersionDetails populates the GeneratedCPEs and Vulnerabilities for an OSVersion.
func (svc *Service) populateOSVersionDetails(ctx context.Context, osVersion *fleet.OSVersion, includeCVSS bool, teamID *uint, includeKernels bool, maxVulnerabilities *int) error {
	// Populate GeneratedCPEs
	if osVersion.Platform == "darwin" {
		osVersion.GeneratedCPEs = []string{
			fmt.Sprintf("cpe:2.3:o:apple:macos:%s:*:*:*:*:*:*:*", osVersion.Version),
			fmt.Sprintf("cpe:2.3:o:apple:mac_os_x:%s:*:*:*:*:*:*:*", osVersion.Version),
		}
	}

	// Populate Vulnerabilities
	vulnData, err := svc.ds.ListVulnsByOsNameAndVersion(ctx, osVersion.NameOnly, osVersion.Version, includeCVSS, teamID, maxVulnerabilities)
	if err != nil {
		return err
	}

	osVersion.Vulnerabilities = make(fleet.Vulnerabilities, 0) // avoid null in JSON
	osVersion.VulnerabilitiesCount = vulnData.Count
	for _, vuln := range vulnData.Vulnerabilities {
		vuln.DetailsLink = fmt.Sprintf("https://nvd.nist.gov/vuln/detail/%s", vuln.CVE)
		osVersion.Vulnerabilities = append(osVersion.Vulnerabilities, vuln)
	}

	if fleet.IsLinux(osVersion.Platform) && includeKernels {
		emptyKernels := make([]*fleet.Kernel, 0)
		osVersion.Kernels = &emptyKernels // avoid null in JSON, pointer to empty slice shows as []
		kernels, err := svc.ds.ListKernelsByOS(ctx, osVersion.OSVersionID, teamID)
		if err != nil {
			return err
		}

		if len(kernels) > 0 {
			osVersion.Kernels = &kernels
		}
	}

	return nil
}

////////////////////////////////////////////////////////////////////////////////
// Encryption Key
////////////////////////////////////////////////////////////////////////////////

type getHostEncryptionKeyRequest struct {
	Identifier string `url:"id"`
	// AllowArchivedSerialLookup indicates whether to allow falling back to using the host's serial number
	// when checking the archived disk encryption key.
	AllowArchivedSerialLookup bool `query:"allow_serial_lookup,optional"`
}

type getHostEncryptionKeyResponse struct {
	Err           error                        `json:"error,omitempty"`
	EncryptionKey *fleet.HostDiskEncryptionKey `json:"encryption_key,omitempty"`
	HostID        uint                         `json:"host_id,omitempty"`
}

func (r getHostEncryptionKeyResponse) Error() error { return r.Err }

func getHostEncryptionKey(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostEncryptionKeyRequest)
	key, hostID, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.HostDiskEncryptionKey, error) {
		return svc.HostEncryptionKey(ctx, hostID, req.AllowArchivedSerialLookup)
	})
	if err != nil {
		return getHostEncryptionKeyResponse{Err: err}, nil
	}
	return getHostEncryptionKeyResponse{EncryptionKey: key, HostID: hostID}, nil
}

func (svc *Service) HostEncryptionKey(ctx context.Context, id uint, allowArchivedSerialLookup bool) (*fleet.HostDiskEncryptionKey, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting host encryption key")
	}

	// Permissions to read encryption keys are exactly the same
	// as the ones required to read hosts.
	if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
		return nil, err
	}

	svc.logger.InfoContext(ctx, "retrieving host disk encryption key", "host_id", host.ID, "host_name", host.DisplayName())
	key, err := svc.getHostDiskEncryptionKey(ctx, host, allowArchivedSerialLookup)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting host encryption key")
	}

	err = svc.NewActivity(
		ctx,
		authz.UserFromContext(ctx),
		fleet.ActivityTypeReadHostDiskEncryptionKey{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		},
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create read host disk encryption key activity")
	}

	return key, nil
}

// windowsKeyReescrowPending reports whether the server is asking a Windows host for a new recovery key, so a failed read
// can say one is coming. It follows the orbit config and the escrow endpoint: the stored key is not known to be
// decryptable, Windows MDM is on, the host is enrolled in it, and its fleet enforces disk encryption.
func (svc *Service) windowsKeyReescrowPending(ctx context.Context, host *fleet.Host, storedKeyUndecryptable bool) (bool, error) {
	if !storedKeyUndecryptable {
		return false, nil
	}
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "get app config")
	}
	if !appConfig.MDM.WindowsEnabledAndConfigured {
		return false, nil
	}
	diskEncryption, err := svc.ds.GetConfigEnableDiskEncryption(ctx, host.TeamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "get disk encryption config")
	}
	if !diskEncryption.WindowsEnabled {
		return false, nil
	}
	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check whether host is connected to Fleet MDM")
	}
	return connected, nil
}

func (svc *Service) getHostDiskEncryptionKey(ctx context.Context, host *fleet.Host, allowArchivedSerialLookup bool) (*fleet.HostDiskEncryptionKey, error) {
	// First, determine the decryption function based on the host platform and configuration.
	var decryptFn func(b64 string) (string, error)
	switch {
	case host.IsLUKSSupported():
		if svc.config.Server.PrivateKey == "" {
			return nil, errors.New("private key is unavailable")
		}
		decryptFn = func(b64 string) (string, error) {
			return mdm.DecodeAndDecrypt(b64, svc.config.Server.PrivateKey)
		}
	case host.FleetPlatform() == "windows":
		// The server private key is tried first: it reads every key escrowed by this release and is cheap to try. Keys
		// escrowed by older releases are encrypted to the WSTEP certificate until the hourly job re-encrypts them, so
		// the certificate is the fallback, loaded only then. Older releases needed no private key, so a deployment
		// without one still reads its legacy keys. Windows MDM does not need to be on to read a key.
		if svc.config.Server.PrivateKey == "" && !svc.config.MDM.IsMicrosoftWSTEPSet() {
			return nil, errors.New("private key is unavailable")
		}
		decryptFn = func(b64 string) (string, error) {
			plain, err := "", errors.New("private key is unavailable")
			if svc.config.Server.PrivateKey != "" {
				plain, err = mdm.DecodeAndDecrypt(b64, svc.config.Server.PrivateKey)
			}
			if err == nil || !svc.config.MDM.IsMicrosoftWSTEPSet() {
				return plain, err
			}
			cert, _, _, err := svc.config.MDM.MicrosoftWSTEP()
			if err != nil {
				return "", ctxerr.Wrap(ctx, err, "getting Microsoft WSTEP certificate to decrypt key")
			}
			b, err := mdm.DecryptBase64CMSWithKey(b64, cert.PrivateKey)
			return string(b), err
		}
	default:
		// Fallback to using Apple MDM CA assets for decryption.
		if err := svc.VerifyMDMAppleConfigured(ctx); err != nil {
			return nil, err
		}
		// Include previously-rolled-over CA certs so keys escrowed against an
		// earlier CA still decrypt with the (unchanged) private key.
		certs, key, err := assets.CACertsAndKeyForDecryption(ctx, svc.ds)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "loading existing assets from the database")
		}
		decryptFn = func(b64 string) (string, error) {
			b, err := mdm.DecryptBase64CMSWithCerts(b64, key, certs)
			return string(b), err
		}
	}

	// Next, get host disk encryption key and archived key, if any
	key, err := svc.ds.GetHostDiskEncryptionKey(ctx, host.ID)
	if err != nil && !fleet.IsNotFound(err) {
		return nil, ctxerr.Wrap(ctx, err, "getting host encryption key")
	}
	// Captured before the decrypt attempt below overwrites it.
	storedKeyUndecryptable := key != nil && (key.Decryptable == nil || !*key.Decryptable)
	// Same rule the rotate endpoint uses, so a marker it would replace isn't
	// reported as pending.
	var rotationPending bool
	if key != nil && key.RotationCommandUUID != nil {
		rotationPending, err = svc.ds.IsHostDiskEncryptionKeyRotationInProgress(ctx, host.ID, host.UUID, *key.RotationCommandUUID,
			fleet.DiskEncryptionKeyRotationStaleAfter)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "checking pending disk encryption key rotation")
		}
	}
	// The archived fallback exists for macOS, where re-enrollment clears the
	// current row while the archived FileVault key is still valid. On Linux the
	// current row is authoritative: it only goes missing once the verify query
	// proved the key slot is gone, so the archived key is known to be dead.
	var archivedKey *fleet.HostArchivedDiskEncryptionKey
	if !host.IsLUKSSupported() {
		// Check global-scoped permission only for falling back to serial
		if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionRead); err != nil {
			// The user can't read hosts without a team-id, global scoped - limit the fallback to only host ID.
			// We discard the error here to avoid permission oracle probing.
			allowArchivedSerialLookup = false
		}
		archivedKey, err = svc.ds.GetHostArchivedDiskEncryptionKey(ctx, host, allowArchivedSerialLookup)
		if err != nil && !fleet.IsNotFound(err) {
			return nil, ctxerr.Wrap(ctx, err, "getting host archived disk encryption key")
		}
	}
	if key == nil && archivedKey == nil {
		return nil, ctxerr.Wrap(ctx, newNotFoundError(), "host encryption key is not set")
	}

	var decrypted string
	var decryptErrs []error
	if key != nil && key.Base64Encrypted != "" {
		// Assume the current key is not decryptable.
		key.Decryptable = ptr.Bool(false)
		key.DecryptedValue = ""

		// Try to decrypt the current key.
		decrypted, err = decryptFn(key.Base64Encrypted)
		switch {
		case err != nil:
			decryptErrs = append(decryptErrs, fmt.Errorf("decrypting host disk encryption key: %w", err))
		case decrypted == "":
			decryptErrs = append(decryptErrs, fmt.Errorf("decrypted host disk encryption key is empty for host %d", host.ID))
		default:
			svc.logger.InfoContext(ctx, "decrypted current host disk encryption key", "host_id", host.ID)
			key.Decryptable = ptr.Bool(true)
			key.DecryptedValue = decrypted
			key.RotationPending = rotationPending

			return key, nil // Return the decrypted key immediately if successful.
		}
	}

	// If we have an archived key, try to decrypt it.
	if archivedKey != nil && archivedKey.Base64Encrypted != "" {
		decrypted, err = decryptFn(archivedKey.Base64Encrypted)
		switch {
		case err != nil:
			decryptErrs = append(decryptErrs, fmt.Errorf("decrypting archived disk encryption key: %w", err))
		case decrypted == "":
			decryptErrs = append(decryptErrs, fmt.Errorf("decrypted archived disk encryption key is empty for host %d", host.ID))
		default:
			svc.logger.InfoContext(ctx, "decrypted archived host disk encryption key", "host_id", host.ID)

			// We successfully decrypted the archived key so we'll use it in place of the current key.
			key = &fleet.HostDiskEncryptionKey{
				HostID:              host.ID,
				Base64Encrypted:     archivedKey.Base64Encrypted,
				Base64EncryptedSalt: archivedKey.Base64EncryptedSalt,
				KeySlot:             archivedKey.KeySlot,
				Decryptable:         ptr.Bool(true),
				DecryptedValue:      decrypted,
				UpdatedAt:           archivedKey.CreatedAt,
				RotationPending:     rotationPending,
			}
		}
	}

	if len(decryptErrs) > 0 {
		// If we have any decryption errors, log them.
		svc.logger.ErrorContext(ctx, "decryption errors for host disk encryption key", "host_id", host.ID, "errors", errors.Join(decryptErrs...))
	}

	if key == nil || key.DecryptedValue == "" {
		if len(decryptErrs) > 0 {
			// On Apple hosts this happens after MDM was turned off and back on, which replaces the CA that the host
			// encrypted to. On Windows the server did the encrypting, so the host is asked for a new key once the stored
			// one is marked undecryptable.
			msg := "Couldn't decrypt the disk encryption key. The decryption certificate and key are invalid because MDM has been turned off."
			if host.FleetPlatform() == "windows" {
				msg = "Couldn't decrypt the disk encryption key."
				reescrow, err := svc.windowsKeyReescrowPending(ctx, host, storedKeyUndecryptable)
				if err != nil {
					return nil, err
				}
				if reescrow {
					msg += " The host will escrow a new one when it comes online."
				}
			}
			return nil, ctxerr.Wrap(ctx, fleet.NewUserMessageError(
				errors.New(msg),
				http.StatusUnprocessableEntity,
			), "host encryption key decryption failed")
		}
		// No key found at all
		return nil, ctxerr.Wrap(ctx, newNotFoundError(), "host encryption key")
	}

	return key, nil
}

////////////////////////////////////////////////////////////////////////////////
// Host Health
////////////////////////////////////////////////////////////////////////////////

type getHostHealthRequest struct {
	Identifier string `url:"id"`
}

type getHostHealthResponse struct {
	Err        error             `json:"error,omitempty"`
	HostID     uint              `json:"host_id,omitempty"`
	HostHealth *fleet.HostHealth `json:"health,omitempty"`
}

func (r getHostHealthResponse) Error() error { return r.Err }

func getHostHealthEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostHealthRequest)
	hh, hostID, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.HostHealth, error) {
		return svc.GetHostHealth(ctx, hostID)
	})
	if err != nil {
		return getHostHealthResponse{Err: err}, nil
	}

	// remove TeamID as it's needed for authorization internally but is not part of the external API
	hh.TeamID = nil

	return getHostHealthResponse{HostID: hostID, HostHealth: hh}, nil
}

func (svc *Service) GetHostHealth(ctx context.Context, id uint) (*fleet.HostHealth, error) {
	svc.authz.SkipAuthorization(ctx)
	hh, err := svc.ds.GetHostHealth(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := svc.authz.Authorize(ctx, hh, fleet.ActionRead); err != nil {
		return nil, err
	}

	return hh, nil
}

func (svc *Service) HostLiteByID(ctx context.Context, id uint) (*fleet.HostLite, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	host, err := svc.ds.HostLiteByID(ctx, id)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host by id")
	}

	if err := svc.authz.Authorize(ctx, fleet.Host{
		TeamID: host.TeamID,
	}, fleet.ActionRead); err != nil {
		return nil, err
	}

	return host, nil
}

func hostListOptionsFromFilters(filter *map[string]interface{}) (*fleet.HostListOptions, *uint, error) {
	var labelID *uint

	if filter == nil {
		return nil, nil, nil
	}

	opt := fleet.HostListOptions{}

	for k, v := range *filter {
		switch k {
		case "label_id":
			if l, ok := v.(float64); ok { // json unmarshals numbers as float64
				lid := uint(l)
				labelID = &lid
			} else {
				return nil, nil, badRequest("label_id must be a number")
			}
		case "fleet_id":
			if teamID, ok := v.(float64); ok { // json unmarshals numbers as float64
				teamID := uint(teamID)
				opt.TeamFilter = &teamID
			} else {
				return nil, nil, badRequest("fleet_id must be a number")
			}
		case "status":
			status, ok := v.(string)
			if !ok {
				return nil, nil, badRequest("status must be a string")
			}
			if !fleet.HostStatus(status).IsValid() {
				return nil, nil, badRequest("status must be one of: new, online, offline, missing, mia, enrolled")
			}
			opt.StatusFilter = fleet.HostStatus(status)
		case "query":
			query, ok := v.(string)
			if !ok {
				return nil, nil, badRequest("query must be a string")
			}
			if query == "" {
				return nil, nil, badRequest("query must not be empty")
			}
			opt.MatchQuery = query

		default:
			// team_id is the only old name filters took.
			if k == "team_id" {
				return nil, nil, &endpointer.RemovedKeyError{Key: k}
			}
			return nil, nil, badRequest(fmt.Sprintf("unknown filter key: %s", k))
		}
	}

	return &opt, labelID, nil
}

////////////////////////////////////////////////////////////////////////////////
// Host Labels
////////////////////////////////////////////////////////////////////////////////

type addLabelsToHostRequest struct {
	ID     uint     `url:"id"`
	Labels []string `json:"labels"`
}

type addLabelsToHostResponse struct {
	Err error `json:"error,omitempty"`
}

func (r addLabelsToHostResponse) Error() error { return r.Err }

func addLabelsToHostEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*addLabelsToHostRequest)
	if err := svc.AddLabelsToHost(ctx, req.ID, req.Labels); err != nil {
		return addLabelsToHostResponse{Err: err}, nil
	}
	return addLabelsToHostResponse{}, nil
}

func (svc *Service) AddLabelsToHost(ctx context.Context, id uint, labelNames []string) error {
	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		svc.authz.SkipAuthorization(ctx)
		return ctxerr.Wrap(ctx, err, "load host")
	}

	if err := svc.authz.Authorize(ctx, host, fleet.ActionWriteHostLabel); err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	var tmID uint
	if host.TeamID != nil {
		tmID = *host.TeamID
	}

	labelNames = server.RemoveDuplicatesFromSlice(labelNames)
	labelIDs, err := svc.validateLabelNames(ctx, "add", labelNames, tmID)
	if err != nil {
		return err
	}
	if len(labelIDs) == 0 {
		return nil
	}

	before, err := svc.hostLabelIDs(ctx, host.ID)
	if err != nil {
		return err
	}

	if err := svc.ds.AddLabelsToHost(ctx, host.ID, labelIDs); err != nil {
		return ctxerr.Wrap(ctx, err, "add labels to host")
	}

	return svc.emitHostLabelActivities(ctx, host, labelNames, true, before)
}

func removeLabelsFromHostEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.RemoveLabelsFromHostRequest)
	if err := svc.RemoveLabelsFromHost(ctx, req.ID, req.Labels); err != nil {
		return fleet.RemoveLabelsFromHostResponse{Err: err}, nil
	}
	return fleet.RemoveLabelsFromHostResponse{}, nil
}

func (svc *Service) RemoveLabelsFromHost(ctx context.Context, id uint, labelNames []string) error {
	host, err := svc.ds.HostLite(ctx, id)
	if err != nil {
		svc.authz.SkipAuthorization(ctx)
		return ctxerr.Wrap(ctx, err, "load host")
	}

	if err := svc.authz.Authorize(ctx, host, fleet.ActionWriteHostLabel); err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	var tmID uint
	if host.TeamID != nil {
		tmID = *host.TeamID
	}

	labelNames = server.RemoveDuplicatesFromSlice(labelNames)
	labelIDs, err := svc.validateLabelNames(ctx, "remove", labelNames, tmID)
	if err != nil {
		return err
	}
	if len(labelIDs) == 0 {
		return nil
	}

	before, err := svc.hostLabelIDs(ctx, host.ID)
	if err != nil {
		return err
	}

	if err := svc.ds.RemoveLabelsFromHost(ctx, host.ID, labelIDs); err != nil {
		return ctxerr.Wrap(ctx, err, "remove labels from host")
	}

	return svc.emitHostLabelActivities(ctx, host, labelNames, false, before)
}

// hostLabelIDs returns the IDs of the labels the host is in. It reads from the
// primary so that a membership change made just before is not missed.
func (svc *Service) hostLabelIDs(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
	labels, err := svc.ds.ListLabelsForHost(ctxdb.RequirePrimary(ctx, true), hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list labels for host")
	}
	ids := make(map[uint]struct{}, len(labels))
	for _, l := range labels {
		ids[l.ID] = struct{}{}
	}
	return ids, nil
}

// emitHostLabelActivities emits an edited_label activity per label in an
// add/remove-labels-on-host call, and an added_label_to_host (or
// removed_label_from_host) activity for each label whose membership actually
// changed. before holds the host's label IDs from before the call, and
// labelNames are assumed already validated against the host's team scope.
func (svc *Service) emitHostLabelActivities(ctx context.Context, host *fleet.Host, labelNames []string, added bool, before map[uint]struct{}) error {
	if len(labelNames) == 0 {
		return nil
	}
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return fleet.ErrNoContext
	}
	var hostTeamID uint
	if host.TeamID != nil {
		hostTeamID = *host.TeamID
	}
	labels, err := svc.ds.LabelsByName(ctx, labelNames, fleet.TeamFilter{
		User:   authz.UserFromContext(ctx),
		TeamID: &hostTeamID,
	})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "look up labels for edited_label activity")
	}
	// Validated labels are either global or on hostTeamID, so at most one
	// distinct non-nil team_id is involved — resolve its name once.
	var teamName *string
	for _, l := range labels {
		if l.TeamID != nil {
			teamName, err = svc.lookupTeamName(ctx, l.TeamID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "lookup team name for label activity")
			}
			break
		}
	}
	for _, name := range labelNames {
		l, ok := labels[name]
		if !ok {
			continue
		}
		fleetName := teamName
		if l.TeamID == nil {
			fleetName = nil
		}
		if err := svc.NewActivity(ctx, vc.User, fleet.ActivityTypeEditedLabel{
			ID:        l.ID,
			Name:      l.Name,
			FleetID:   l.TeamID,
			FleetName: fleetName,
		}); err != nil {
			return ctxerr.Wrap(ctx, err, "create activity for edited label")
		}

		// Adding a label the host already has, or removing one it doesn't have,
		// changes nothing.
		if _, had := before[l.ID]; had == added {
			continue
		}

		var hostActivity fleet.ActivityDetails = fleet.ActivityTypeRemovedLabelFromHost{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
			LabelID:         l.ID,
			LabelName:       l.Name,
		}
		if added {
			hostActivity = fleet.ActivityTypeAddedLabelToHost{
				HostID:          host.ID,
				HostDisplayName: host.DisplayName(),
				LabelID:         l.ID,
				LabelName:       l.Name,
			}
		}
		if err := svc.NewActivity(ctx, vc.User, hostActivity); err != nil {
			return ctxerr.Wrap(ctx, err, "create activity for host label change")
		}
	}
	return nil
}

func (svc *Service) validateLabelNames(ctx context.Context, action string, labelNames []string, teamID uint) ([]uint, error) {
	if len(labelNames) == 0 {
		return nil, nil
	}

	// Filter out empty label string.
	for i, labelName := range labelNames {
		if labelName == "" {
			labelNames = append(labelNames[:i], labelNames[i+1:]...)
			break
		}
	}
	if len(labelNames) == 0 {
		return nil, nil
	}

	// team ID is always set because we are assigning labels to an entity; no-team entities can only use global labels
	labels, err := svc.ds.LabelIDsByName(ctx, labelNames, fleet.TeamFilter{TeamID: &teamID, User: authz.UserFromContext(ctx)})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting label IDs by name")
	}

	var labelsNotFound []string
	for _, labelName := range labelNames {
		if _, ok := labels[labelName]; !ok {
			labelsNotFound = append(labelsNotFound, "\""+labelName+"\"")
		}
	}

	if len(labelsNotFound) > 0 {
		sort.Slice(labelsNotFound, func(i, j int) bool {
			// Ignore quotes to sort.
			return labelsNotFound[i][1:len(labelsNotFound[i])-1] < labelsNotFound[j][1:len(labelsNotFound[j])-1]
		})
		return nil, &fleet.BadRequestError{
			Message: fmt.Sprintf(
				"Couldn't %s labels. Labels not found: %s. All labels must exist and be either global or on the same fleet as the host.",
				action,
				strings.Join(labelsNotFound, ", "),
			),
		}
	}

	var dynamicLabels []string
	for labelName, labelID := range labels {
		// we use a global admin filter because we want to get that label
		// regardless of user roles
		filter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}
		label, _, err := svc.ds.Label(ctx, labelID, filter)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load label from id")
		}
		if label.LabelMembershipType != fleet.LabelMembershipTypeManual {
			dynamicLabels = append(dynamicLabels, "\""+labelName+"\"")
		}
	}

	if len(dynamicLabels) > 0 {
		sort.Slice(dynamicLabels, func(i, j int) bool {
			// Ignore quotes to sort.
			return dynamicLabels[i][1:len(dynamicLabels[i])-1] < dynamicLabels[j][1:len(dynamicLabels[j])-1]
		})
		return nil, &fleet.BadRequestError{
			Message: fmt.Sprintf(
				"Couldn't %s labels. Labels are dynamic: %s. Dynamic labels can not be assigned to hosts manually.",
				action,
				strings.Join(dynamicLabels, ", "),
			),
		}
	}

	labelIDs := make([]uint, 0, len(labels))
	for _, labelID := range labels {
		labelIDs = append(labelIDs, labelID)
	}

	return labelIDs, nil
}

////////////////////////////////////////////////////////////////////////////////
// Host Software
////////////////////////////////////////////////////////////////////////////////

type getHostSoftwareRequest struct {
	Identifier string `url:"id"`
	fleet.HostSoftwareTitleListOptions
}

type getHostSoftwareResponse struct {
	Software []*fleet.HostSoftwareWithInstaller `json:"software"`
	Count    int                                `json:"count"`
	Meta     *fleet.PaginationMetadata          `json:"meta,omitempty"`
	Err      error                              `json:"error,omitempty"`
}

func (r getHostSoftwareResponse) Error() error { return r.Err }

func (r getHostSoftwareRequest) DecodeRequest(ctx context.Context, req *http.Request) (interface{}, error) {
	type defaultDecodeRequest struct {
		Identifier string `url:"id"`
		fleet.HostSoftwareTitleListOptions
	}

	defaultDecoder := makeDecoder(defaultDecodeRequest{}, platform_http.MaxRequestBodySize)
	decoded, err := defaultDecoder(ctx, req)
	if err != nil {
		return nil, err
	}

	result := decoded.(*defaultDecodeRequest)
	queryParams := req.URL.Query()
	_, wasIncludeAvailableForInstallSet := queryParams["include_available_for_install"]
	result.HostSoftwareTitleListOptions.IncludeAvailableForInstallExplicitlySet = wasIncludeAvailableForInstallSet

	finalResult := getHostSoftwareRequest{
		Identifier:                   result.Identifier,
		HostSoftwareTitleListOptions: result.HostSoftwareTitleListOptions,
	}

	return &finalResult, nil
}

func getHostSoftwareEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostSoftwareRequest)
	var meta *fleet.PaginationMetadata
	res, _, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (res []*fleet.HostSoftwareWithInstaller, err error) {
		res, meta, err = svc.ListHostSoftware(ctx, hostID, req.HostSoftwareTitleListOptions)
		return res, err
	})
	if err != nil {
		return getHostSoftwareResponse{Err: err}, nil
	}
	if res == nil {
		res = []*fleet.HostSoftwareWithInstaller{}
	}
	return getHostSoftwareResponse{Software: res, Meta: meta, Count: int(meta.TotalResults)}, nil //nolint:gosec // dismiss G115
}

func (svc *Service) ListHostSoftware(ctx context.Context, hostID uint, opts fleet.HostSoftwareTitleListOptions) ([]*fleet.HostSoftwareWithInstaller, *fleet.PaginationMetadata, error) {
	// Default to only showing inventory (excluding software available for install but not in
	// inventory). Callers can explicitly set include_available_for_install=true to also see
	// library items. See #41631.
	var includeAvailableForInstall bool

	var host *fleet.Host
	if !svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) &&
		!svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL) {

		if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
			return nil, nil, err
		}

		h, err := svc.ds.HostLite(ctx, hostID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get host lite")
		}
		host = h

		// Authorize again with team loaded now that we have team_id
		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return nil, nil, err
		}
	} else {
		h, ok := hostctx.FromContext(ctx)
		if !ok {
			return nil, nil, ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		}
		host = h
	}

	// Vulnerability severity filters (CVSS score, known exploit) and the AI tools filter are Fleet Premium features.
	// This applies to both the user-authenticated host software endpoint and the
	// device-authenticated "My device" software endpoint. The vulnerable=true requirement for
	// the severity filters is enforced in the datastore.
	if opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0 || opts.KnownExploit || opts.AITool {
		if !license.IsPremium(ctx) {
			return nil, nil, fleet.ErrMissingLicense
		}
	}

	typeFilter, err := fleet.ParseSoftwareTypeFilter(opts.Source, opts.ExtensionFor)
	if err != nil {
		return nil, nil, err
	}
	opts.TypeFilter = typeFilter

	mdmEnrolled, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "checking mdm enrollment status")
	}

	if opts.IncludeAvailableForInstallExplicitlySet {
		includeAvailableForInstall = opts.IncludeAvailableForInstall
	}

	// cursor-based pagination is not supported
	opts.ListOptions.After = ""
	// custom ordering is not supported, always by name (but asc/desc is configurable)
	opts.ListOptions.OrderKey = "name"
	// always include metadata
	opts.ListOptions.IncludeMetadata = true
	opts.IncludeAvailableForInstall = includeAvailableForInstall || opts.SelfServiceOnly
	opts.IsMDMEnrolled = mdmEnrolled

	software, meta, err := svc.ds.ListHostSoftware(ctx, host, opts)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "list host software")
	}
	if !license.IsPremium(ctx) {
		for _, s := range software {
			s.AITool = nil
		}
	}

	if len(software) > 0 {
		var titleIDs []uint
		softwareByTitleID := make(map[uint]*fleet.HostSoftwareWithInstaller)
		for _, s := range software {
			titleIDs = append(titleIDs, s.ID)
			softwareByTitleID[s.ID] = s
		}
		categories, err := svc.ds.GetCategoriesForSoftwareTitles(ctx, titleIDs, host.TeamID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "getting categories for software titles")
		}

		for id, c := range categories {
			if s, ok := softwareByTitleID[id]; ok && s.IsAppStoreApp() {
				softwareByTitleID[id].AppStoreApp.Categories = c
			}
			if s, ok := softwareByTitleID[id]; ok && s.IsPackage() {
				softwareByTitleID[id].SoftwarePackage.Categories = c
			}

		}
	}

	return software, meta, nil
}

////////////////////////////////////////////////////////////////////////////////
// Host Certificates
////////////////////////////////////////////////////////////////////////////////

type listHostCertificatesRequest struct {
	Identifier string `url:"id"`
	fleet.ListOptions
}

var listHostCertificatesSortCols = map[string]bool{
	"common_name":     true,
	"not_valid_after": true,
}

func (r *listHostCertificatesRequest) ValidateRequest() error {
	if r.ListOptions.OrderKey != "" && !listHostCertificatesSortCols[r.ListOptions.OrderKey] {
		return badRequest("invalid order key")
	}
	return nil
}

type listHostCertificatesResponse struct {
	Certificates []*fleet.HostCertificatePayload `json:"certificates"`
	Meta         *fleet.PaginationMetadata       `json:"meta,omitempty"`
	Count        uint                            `json:"count"`
	Err          error                           `json:"error,omitempty"`
}

func (r listHostCertificatesResponse) Error() error { return r.Err }

func listHostCertificatesEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*listHostCertificatesRequest)
	var meta *fleet.PaginationMetadata
	res, _, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (res []*fleet.HostCertificatePayload, err error) {
		res, meta, err = svc.ListHostCertificates(ctx, hostID, req.ListOptions)
		return res, err
	})
	if err != nil {
		return listHostCertificatesResponse{Err: err}, nil
	}
	if res == nil {
		res = []*fleet.HostCertificatePayload{}
	}
	return listHostCertificatesResponse{Certificates: res, Meta: meta, Count: meta.TotalResults}, nil
}

func (svc *Service) ListHostCertificates(ctx context.Context, hostID uint, opts fleet.ListOptions) ([]*fleet.HostCertificatePayload, *fleet.PaginationMetadata, error) {
	if !svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceToken) &&
		!svc.authz.IsAuthenticatedWith(ctx, authzctx.AuthnDeviceURL) {
		host, err := svc.ds.HostLite(ctx, hostID)
		if err != nil {
			svc.authz.SkipAuthorization(ctx)
			return nil, nil, ctxerr.Wrap(ctx, err, "failed to load host")
		}
		if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
			return nil, nil, err
		}
	}

	// query/after not supported, always include pagination info
	opts.MatchQuery = ""
	opts.After = ""
	opts.IncludeMetadata = true
	// default sort order is common name ascending
	if opts.OrderKey == "" {
		opts.OrderKey = "common_name"
	}

	certs, meta, err := svc.ds.ListHostCertificates(ctx, hostID, opts)
	if err != nil {
		return nil, nil, err
	}

	payload := make([]*fleet.HostCertificatePayload, 0, len(certs))
	for _, cert := range certs {
		payload = append(payload, cert.ToPayload())
	}
	return payload, meta, nil
}

////////////////////////////////////////////////////////////////////////////////
// Get Host Recovery Lock Password
////////////////////////////////////////////////////////////////////////////////

type getHostRecoveryLockPasswordRequest struct {
	Identifier string `url:"id"`
}

type recoveryLockPasswordPayload struct {
	Password     *string    `json:"password"`
	UpdatedAt    time.Time  `json:"updated_at"`
	AutoRotateAt *time.Time `json:"auto_rotate_at,omitempty"`
}

type getHostRecoveryLockPasswordResponse struct {
	HostID               uint                         `json:"host_id"`
	RecoveryLockPassword *recoveryLockPasswordPayload `json:"recovery_lock_password"`
	Err                  error                        `json:"error,omitempty"`
}

func (r getHostRecoveryLockPasswordResponse) Error() error { return r.Err }

func getHostRecoveryLockPasswordEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostRecoveryLockPasswordRequest)
	password, hostID, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.HostRecoveryLockPassword, error) {
		return svc.GetHostRecoveryLockPassword(ctx, hostID)
	})
	if err != nil {
		return getHostRecoveryLockPasswordResponse{Err: err}, nil
	}
	return getHostRecoveryLockPasswordResponse{
		HostID: hostID,
		RecoveryLockPassword: &recoveryLockPasswordPayload{
			Password:     password.Password,
			UpdatedAt:    password.UpdatedAt,
			AutoRotateAt: password.AutoRotateAt,
		},
	}, nil
}

func (svc *Service) GetHostRecoveryLockPassword(ctx context.Context, hostID uint) (*fleet.HostRecoveryLockPassword, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

////////////////////////////////////////////////////////////////////////////////
// Rotate Host Recovery Lock Password
////////////////////////////////////////////////////////////////////////////////

type rotateRecoveryLockPasswordRequest struct {
	HostID uint `url:"id"`
}

type rotateRecoveryLockPasswordResponse struct {
	Err error `json:"error,omitempty"`
}

func (r rotateRecoveryLockPasswordResponse) Error() error { return r.Err }

func rotateRecoveryLockPasswordEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*rotateRecoveryLockPasswordRequest)
	err := svc.RotateRecoveryLockPassword(ctx, req.HostID)
	if err != nil {
		return rotateRecoveryLockPasswordResponse{Err: err}, nil
	}
	return rotateRecoveryLockPasswordResponse{}, nil
}

func (svc *Service) RotateRecoveryLockPassword(ctx context.Context, hostID uint) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

////////////////////////////////////////////////////////////////////////////////
// Rotate Host Disk Encryption Key
////////////////////////////////////////////////////////////////////////////////

type rotateDiskEncryptionKeyRequest struct {
	HostID uint `url:"id"`
}

type rotateDiskEncryptionKeyResponse struct {
	Err error `json:"error,omitempty"`
}

func (r rotateDiskEncryptionKeyResponse) Error() error { return r.Err }

func rotateDiskEncryptionKeyEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*rotateDiskEncryptionKeyRequest)
	if err := svc.RotateDiskEncryptionKey(ctx, req.HostID); err != nil {
		return rotateDiskEncryptionKeyResponse{Err: err}, nil
	}
	return rotateDiskEncryptionKeyResponse{}, nil
}

func (svc *Service) RotateDiskEncryptionKey(ctx context.Context, hostID uint) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

// //////////////////////////////////////////////////////////////////////////////
// Get Host Managed Account Password
// //////////////////////////////////////////////////////////////////////////////

type getHostManagedAccountPasswordRequest struct {
	Identifier string `url:"id"`
}

type getHostManagedAccountPasswordResponse struct {
	HostID              uint                                   `json:"host_id"`
	ManagedLocalAccount *fleet.HostManagedLocalAccountPassword `json:"managed_account_password"`
	Err                 error                                  `json:"error,omitempty"`
}

func (r getHostManagedAccountPasswordResponse) Error() error { return r.Err }

func getHostManagedAccountPasswordEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getHostManagedAccountPasswordRequest)
	pwd, hostID, err := hostByIDOrIdentifier(ctx, svc, req.Identifier, func(hostID uint) (*fleet.HostManagedLocalAccountPassword, error) {
		return svc.GetHostManagedAccountPassword(ctx, hostID)
	})
	if err != nil {
		return getHostManagedAccountPasswordResponse{Err: err}, nil
	}
	return getHostManagedAccountPasswordResponse{HostID: hostID, ManagedLocalAccount: pwd}, nil
}

func (svc *Service) GetHostManagedAccountPassword(ctx context.Context, hostID uint) (*fleet.HostManagedLocalAccountPassword, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

type rotateManagedLocalAccountPasswordRequest struct {
	ID uint `url:"id"`
}

type rotateManagedLocalAccountPasswordResponse struct {
	Err error `json:"error,omitempty"`
}

func (r rotateManagedLocalAccountPasswordResponse) Error() error { return r.Err }

func (r rotateManagedLocalAccountPasswordResponse) Status() int { return http.StatusNoContent }

func rotateManagedLocalAccountPasswordEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*rotateManagedLocalAccountPasswordRequest)
	if err := svc.RotateManagedLocalAccountPassword(ctx, req.ID); err != nil {
		return rotateManagedLocalAccountPasswordResponse{Err: err}, nil
	}
	return rotateManagedLocalAccountPasswordResponse{}, nil
}

func (svc *Service) RotateManagedLocalAccountPassword(ctx context.Context, hostID uint) error {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return fleet.ErrMissingLicense
}

// availableSelfServiceAppleProfiles returns the self-service profiles that apply to the host but are not in profs,
// with a nil status so they read as available to install.
func (svc *Service) availableSelfServiceAppleProfiles(ctx context.Context, host *fleet.Host, profs []fleet.HostMDMAppleProfile) ([]fleet.HostMDMAppleProfile, error) {
	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet MDM")
	}
	if !connected {
		return nil, nil
	}

	teamProfiles, err := svc.ds.ListAppleProfilesForReconcileByTeam(ctx, host.EffectiveTeamID())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list apple profiles for team")
	}

	listed := make(map[string]struct{}, len(profs))
	for _, p := range profs {
		listed[p.ProfileUUID] = struct{}{}
	}
	var candidates []*fleet.AppleProfileForReconcile
	var labelIDs []uint
	for _, p := range teamProfiles {
		if _, ok := listed[p.ProfileUUID]; ok || !p.SelfService {
			continue
		}
		candidates = append(candidates, p)
		for _, l := range slices.Concat(p.IncludeLabels, p.ExcludeLabels) {
			if l.LabelID != nil {
				labelIDs = append(labelIDs, *l.LabelID)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	memberships, err := svc.ds.BulkGetHostLabelMemberships(ctx, []uint{host.ID}, labelIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host label memberships")
	}
	var out []fleet.HostMDMAppleProfile
	for _, p := range candidates {
		if !reconcile.EntityAppliesToHost(p, host.EffectiveTeamID(), host.LabelUpdatedAt, memberships[host.ID], false) {
			continue
		}
		out = append(out, fleet.HostMDMAppleProfile{
			ProfileUUID: p.ProfileUUID,
			Name:        p.ProfileName,
			Identifier:  p.ProfileIdentifier,
			Scope:       p.Scope,
			SelfService: true,
			Hidden:      p.Hidden,
		})
	}
	return out, nil
}
