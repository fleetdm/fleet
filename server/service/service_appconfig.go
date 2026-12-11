package service

import (
	"context"
	"errors"
	"strings"

	"github.com/fleetdm/fleet/v4/server"
	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mail"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
)

func (svc *Service) NewAppConfig(ctx context.Context, p fleet.AppConfig) (*fleet.AppConfig, error) {
	// skipauth: No user context yet when the app config is first created.
	svc.authz.SkipAuthorization(ctx)

	newConfig, err := svc.ds.NewAppConfig(ctx, &p)
	if err != nil {
		return nil, err
	}

	// Set up a default enroll secret
	secret, err := server.GenerateRandomText(fleet.EnrollSecretDefaultLength)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generate enroll secret string")
	}
	secrets := []*fleet.EnrollSecret{
		{
			Secret: secret,
		},
	}
	err = svc.ds.ApplyEnrollSecrets(ctx, nil, secrets)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "save enroll secret")
	}

	return newConfig, nil
}

func (svc *Service) sendTestEmail(ctx context.Context, config *fleet.AppConfig) error {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return fleet.ErrNoContext
	}

	var smtpSettings fleet.SMTPSettings
	if config.SMTPSettings != nil {
		smtpSettings = *config.SMTPSettings
	}

	testMail := fleet.Email{
		Subject: "Hello from Fleet",
		To:      []string{vc.User.Email},
		Mailer: &mail.SMTPTestMailer{
			BaseURL:  emailLinkBaseURL(config.ServerSettings.ServerURL, svc.config.Server.URLPrefix),
			AssetURL: getAssetURL(),
		},
		SMTPSettings: smtpSettings,
		ServerURL:    config.ServerSettings.ServerURL,
	}

	if err := mail.Test(svc.mailService, testMail); err != nil {
		if errors.Is(err, mail.ErrSTARTTLSWithoutSSLTLS) {
			return mail.ErrSTARTTLSWithoutSSLTLS
		}
		return MailError{Message: err.Error()}
	}
	return nil
}

func cleanupURL(url string) string {
	return strings.TrimRight(strings.Trim(url, " \t\n"), "/")
}

func (svc *Service) License(ctx context.Context) (*fleet.LicenseInfo, error) {
	if !svc.authz.IsAuthenticatedWith(ctx, authz_ctx.AuthnDeviceToken) &&
		!svc.authz.IsAuthenticatedWith(ctx, authz_ctx.AuthnDeviceURL) {
		if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
			return nil, err
		}
	}

	licChecker, _ := license.FromContext(ctx)
	// Type assert to get the concrete type to return.
	lic, _ := licChecker.(*fleet.LicenseInfo)

	return lic, nil
}

func (svc *Service) SetupRequired(ctx context.Context) (bool, error) {
	// A lagging replica would report no users and re-open unauthenticated setup.
	hasUsers, err := svc.ds.HasUsers(ctxdb.RequirePrimary(ctx, true))
	if err != nil {
		return false, err
	}
	return !hasUsers, nil
}

func (svc *Service) UpdateIntervalConfig(ctx context.Context) (*fleet.UpdateIntervalConfig, error) {
	return &fleet.UpdateIntervalConfig{
		OSQueryDetail: svc.config.Osquery.DetailUpdateInterval,
		OSQueryPolicy: svc.config.Osquery.PolicyUpdateInterval,
	}, nil
}

func (svc *Service) VulnerabilitiesConfig(ctx context.Context) (*fleet.VulnerabilitiesConfig, error) {
	return &fleet.VulnerabilitiesConfig{
		DatabasesPath:               svc.config.Vulnerabilities.DatabasesPath,
		Periodicity:                 svc.config.Vulnerabilities.Periodicity,
		CPEDatabaseURL:              svc.config.Vulnerabilities.CPEDatabaseURL,
		CPETranslationsURL:          svc.config.Vulnerabilities.CPETranslationsURL,
		CVEFeedPrefixURL:            svc.config.Vulnerabilities.CVEFeedPrefixURL,
		CurrentInstanceChecks:       svc.config.Vulnerabilities.CurrentInstanceChecks,
		DisableDataSync:             svc.config.Vulnerabilities.DisableDataSync,
		RecentVulnerabilityMaxAge:   svc.config.Vulnerabilities.RecentVulnerabilityMaxAge,
		DisableWinOSVulnerabilities: svc.config.Vulnerabilities.DisableWinOSVulnerabilities,
		OSVForVulnerabilities:       svc.config.Vulnerabilities.OSVForVulnerabilities,
	}, nil
}

func (svc *Service) LoggingConfig(ctx context.Context) (*fleet.Logging, error) {
	conf := svc.config
	logging := &fleet.Logging{
		Debug: conf.Logging.Debug,
		Json:  conf.Logging.JSON,
	}

	loggings := []struct {
		plugin string
		target *fleet.LoggingPlugin
	}{
		{
			plugin: conf.Osquery.StatusLogPlugin,
			target: &logging.Status,
		},
		{
			plugin: conf.Osquery.ResultLogPlugin,
			target: &logging.Result,
		},
	}

	if conf.Activity.EnableAuditLog {
		loggings = append(loggings, struct {
			plugin string
			target *fleet.LoggingPlugin
		}{
			plugin: conf.Activity.AuditLogPlugin,
			target: &logging.Audit,
		})
	}

	for _, lp := range loggings {
		switch lp.plugin {
		case "", "filesystem":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "filesystem",
				Config: fleet.FilesystemConfig{
					FilesystemConfig: conf.Filesystem,
				},
			}
		case "webhook":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "webhook",
				Config: fleet.WebhookConfig{
					WebhookConfig: conf.Webhook,
				},
			}
		case "kinesis":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "kinesis",
				Config: fleet.KinesisConfig{
					Region:       conf.Kinesis.Region,
					StatusStream: conf.Kinesis.StatusStream,
					ResultStream: conf.Kinesis.ResultStream,
					AuditStream:  conf.Kinesis.AuditStream,
				},
			}
		case "firehose":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "firehose",
				Config: fleet.FirehoseConfig{
					Region:       conf.Firehose.Region,
					StatusStream: conf.Firehose.StatusStream,
					ResultStream: conf.Firehose.ResultStream,
					AuditStream:  conf.Firehose.AuditStream,
				},
			}
		case "lambda":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "lambda",
				Config: fleet.LambdaConfig{
					Region:         conf.Lambda.Region,
					StatusFunction: conf.Lambda.StatusFunction,
					ResultFunction: conf.Lambda.ResultFunction,
					AuditFunction:  conf.Lambda.AuditFunction,
				},
			}
		case "pubsub":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "pubsub",
				Config: fleet.PubSubConfig{
					PubSubConfig: conf.PubSub,
				},
			}
		case "stdout":
			*lp.target = fleet.LoggingPlugin{Plugin: "stdout"}
		case "kafkarest":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "kafkarest",
				Config: fleet.KafkaRESTConfig{
					StatusTopic: conf.KafkaREST.StatusTopic,
					ResultTopic: conf.KafkaREST.ResultTopic,
					AuditTopic:  conf.KafkaREST.AuditTopic,
					ProxyHost:   conf.KafkaREST.ProxyHost,
				},
			}
		case "nats":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "nats",
				Config: fleet.NatsConfig{
					StatusSubject: conf.Nats.StatusSubject,
					ResultSubject: conf.Nats.ResultSubject,
					AuditSubject:  conf.Nats.AuditSubject,
					Server:        conf.Nats.Server,
				},
			}
		case "splunk":
			*lp.target = fleet.LoggingPlugin{
				Plugin: "splunk",
				Config: fleet.SplunkConfig{
					URL:        conf.Splunk.URL,
					Index:      conf.Splunk.Index,
					Source:     conf.Splunk.Source,
					SourceType: conf.Splunk.SourceType,
				},
			}
		default:
			return nil, ctxerr.Errorf(ctx, "unrecognized logging plugin: %s", lp.plugin)
		}
	}
	return logging, nil
}

func (svc *Service) EmailConfig(ctx context.Context) (*fleet.EmailConfig, error) {
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, err
	}

	conf := svc.config
	var email *fleet.EmailConfig
	switch conf.Email.EmailBackend {
	case "ses":
		email = &fleet.EmailConfig{
			Backend: conf.Email.EmailBackend,
			Config: fleet.SESConfig{
				Region:       conf.SES.Region,
				SourceARN:    conf.SES.SourceArn,
				SenderDomain: conf.SES.SenderDomain,
			},
		}
	default:
		// SES is the only email provider configured as server envs/yaml file, the default implementation, SMTP, is configured via API/UI
		// SMTP config gets its own dedicated section in the AppConfig response
	}

	return email, nil
}

func (svc *Service) PartnershipsConfig(ctx context.Context) (*fleet.Partnerships, error) {
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, err
	}
	enablePrimo := svc.config.Partnerships.EnablePrimo
	if !enablePrimo {
		// for now, since this is the only partnership of this type, exclude the whole struct if not enabled
		return nil, nil
	}
	return &fleet.Partnerships{
		EnablePrimo: svc.config.Partnerships.EnablePrimo,
	}, nil
}

// outboundIdentity is the outbound_identity profile an integration (fleet.OutboundIdentityGoogleWorkspace, ...) is bound to in the server configuration, or nil when it uses the credential stored with its settings.
func (svc *Service) outboundIdentity(binding string) outboundauth.Profile {
	return svc.config.OutboundIdentity.Binding(binding)
}

func (svc *Service) OutboundIdentitySettings(ctx context.Context) (map[string]fleet.OutboundIdentityBinding, error) {
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, err
	}
	bindings := svc.config.OutboundIdentity.Bindings()
	if len(bindings) == 0 {
		return nil, nil
	}
	// Everyone who reads the config can see that an integration is managed in the server configuration; only global admins see who Fleet acts as.
	vc, _ := viewer.FromContext(ctx)
	globalAdmin := vc.User != nil && vc.User.GlobalRole != nil && *vc.User.GlobalRole == fleet.RoleAdmin
	out := make(map[string]fleet.OutboundIdentityBinding, len(bindings))
	for _, b := range bindings {
		binding := fleet.OutboundIdentityBinding{ManagedInServerConfig: true, Profile: b.Profile, Type: b.Type}
		if globalAdmin {
			binding.Principal = b.Principal
		}
		out[b.Binding] = binding
	}
	return out, nil
}

func (svc *Service) AuthSettings(ctx context.Context) (*fleet.AuthSettings, error) {
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, err
	}
	if !svc.config.MDM.OneTimeEnrollSecretsEnabled() {
		// Like Partnerships, omit the whole object while nothing in it is enabled.
		return nil, nil
	}
	return &fleet.AuthSettings{
		MDMAppleOneTimeEnrollSecrets:   svc.config.MDM.AppleOneTimeEnrollSecrets,
		MDMWindowsOneTimeEnrollSecrets: svc.config.MDM.WindowsOneTimeEnrollSecrets,
		MDMAndroidOneTimeEnrollSecrets: svc.config.MDM.AndroidOneTimeEnrollSecrets,
	}, nil
}
