package service

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/fleetdm/fleet/v4/pkg/spec"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/go-kit/kit/endpoint"
)

type setupRequest struct {
	Admin        *fleet.UserPayload `json:"admin"`
	OrgInfo      *fleet.OrgInfo     `json:"org_info"`
	ServerURL    *string            `json:"server_url,omitempty"`
	EnrollSecret *string            `json:"osquery_enroll_secret,omitempty"`
}

type setupResponse struct {
	Admin        *fleet.User    `json:"admin,omitempty"`
	OrgInfo      *fleet.OrgInfo `json:"org_info,omitempty"`
	ServerURL    *string        `json:"server_url"`
	EnrollSecret *string        `json:"osquery_enroll_secret"`
	Token        *string        `json:"token,omitempty"`
	Err          error          `json:"error,omitempty"`
}

func (r setupResponse) Error() error { return r.Err }

func makeSetupEndpoint(svc fleet.Service, logger *slog.Logger, applyStarterLibrary func(ctx context.Context, orgName, serverURL, token string) error) endpoint.Endpoint {
	return func(ctx context.Context, request any) (any, error) {
		req := request.(setupRequest)
		if req.Admin == nil {
			return setupResponse{Err: ctxerr.New(ctx, "setup request must provide admin")}, nil
		}

		adminPayload := *req.Admin
		if adminPayload.Email == nil || *adminPayload.Email == "" {
			err := ctxerr.New(ctx, "admin email cannot be empty")
			return setupResponse{Err: err}, nil
		}
		if adminPayload.Password == nil || *adminPayload.Password == "" {
			err := ctxerr.New(ctx, "admin password cannot be empty")
			return setupResponse{Err: err}, nil
		}
		// The admin is created first and closes setup, so an invalid server URL must be rejected here.
		if err := validateSetupServerURL(ctx, ptr.ValOrZero(req.ServerURL)); err != nil {
			return setupResponse{Err: err}, nil
		}

		// Creating the initial admin is the only race-safe guard on this
		// unauthenticated endpoint, so it must succeed before app config and
		// enroll secrets are overwritten.
		adminPayload.GlobalRole = ptr.String(fleet.RoleAdmin)
		admin, err := svc.CreateInitialUser(ctx, adminPayload)
		if err != nil {
			return setupResponse{Err: err}, nil
		}

		config := &fleet.AppConfig{}
		if req.OrgInfo != nil {
			config.OrgInfo = *req.OrgInfo
		}
		if req.ServerURL != nil {
			config.ServerSettings.ServerURL = *req.ServerURL
		}
		config, err = svc.NewAppConfig(ctx, *config)
		if err != nil {
			logger.ErrorContext(ctx, "setup created the initial admin but failed to save app config and enroll secret", "err", err)
			return setupResponse{Err: err}, nil
		}

		// If everything works to this point, log the user in and return token.
		// If the login fails for some reason, ignore the error and don't return
		// a token, forcing the user to log in manually.
		var token *string
		_, session, err := svc.Login(ctx, *req.Admin.Email, *req.Admin.Password, false)
		if err != nil {
			logger.DebugContext(ctx, "setup login", "endpoint", "setup", "op", "login", "err", err)
		} else {
			token = &session.Key

			// Apply starter library using the admin token we just created
			if req.ServerURL != nil {
				if err := applyStarterLibrary(ctx, config.OrgInfo.OrgName, *req.ServerURL, session.Key); err != nil {
					logger.DebugContext(ctx, "setup apply starter library", "endpoint", "setup", "op", "applyStarterLibrary", "err", err)
					// Continue even if there's an error applying the starter library
				}
			} else {
				logger.DebugContext(ctx, "Skipping starter library application due to missing server URL", "endpoint", "setup")
			}
		}

		return setupResponse{
			Admin:     admin,
			OrgInfo:   &config.OrgInfo,
			ServerURL: req.ServerURL,
			Token:     token,
		}, nil
	}
}

type StarterLibraryOptions struct {
	// Address is where the API requests, which carry Token, are sent. It's separate from ServerURL so that the server can apply the
	// library to itself without calling a URL that came from the setup request.
	Address   string
	Token     string
	ServerURL string
	OrgName   string
	Premium   bool
}

// ApplyStarterLibrary scaffolds the starter GitOps templates via `fleetctl new`
// and applies them via `fleetctl gitops`, producing the same result as a user
// running those commands manually.
//
// The runFleetctl callback should run the fleetctl CLI with the given arguments.
// This keeps the CLI dependency out of the service package.
func ApplyStarterLibrary(
	ctx context.Context,
	opts StarterLibraryOptions,
	logger *slog.Logger,
	runFleetctl func(args []string) error,
) error {
	logger.DebugContext(ctx, "Applying starter library")

	orgName := opts.OrgName
	if orgName == "" {
		orgName = "Fleet"
	}

	// Create a temp directory for the rendered templates.
	tempDir, err := os.MkdirTemp("", "fleet-starter-*")
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer os.RemoveAll(tempDir)

	outDir := filepath.Join(tempDir, "gitops")

	// Render templates using `fleetctl new`.
	if err := runFleetctl([]string{"new", "--org-name", orgName, "--dir", outDir}); err != nil {
		return fmt.Errorf("fleetctl new: %w", err)
	}

	// Set env overrides so GitOpsFromFile can expand $FLEET_URL without
	// polluting the process environment.
	spec.SetEnvOverrides(map[string]string{
		"FLEET_URL": opts.ServerURL,
	})
	defer spec.SetEnvOverrides(nil)

	// Write a temporary fleetctl config file with auth credentials.
	configFile, err := os.CreateTemp(tempDir, "fleetctl-config-*.yml")
	if err != nil {
		return fmt.Errorf("failed to create fleetctl config: %w", err)
	}
	// fleetctl only accepts plain HTTP addresses, such as InternalBaseURL, with tls-skip-verify.
	fmt.Fprintf(configFile, "contexts:\n  default:\n    address: %s\n    tls-skip-verify: true\n    token: %s\n",
		opts.Address, opts.Token)
	configFile.Close()

	// Build the gitops args: global config first, then team configs (premium only).
	args := []string{"gitops", "--config", configFile.Name(), "-f", filepath.Join(outDir, "default.yml")}

	if opts.Premium {
		fleetDir := filepath.Join(outDir, "fleets")
		entries, err := os.ReadDir(fleetDir)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to read fleets directory: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".yml" {
				continue
			}
			args = append(args, "-f", filepath.Join(fleetDir, entry.Name()))
		}
	}

	if err := runFleetctl(args); err != nil {
		return fmt.Errorf("fleetctl gitops: %w", err)
	}

	logger.DebugContext(ctx, "Starter library applied successfully")
	return nil
}
