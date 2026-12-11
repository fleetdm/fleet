package main

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/certificate"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	mdmcrypto "github.com/fleetdm/fleet/v4/server/mdm/crypto"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push/nanopush"
	nanomdm_pushsvc "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push/service"
	scepdepot "github.com/fleetdm/fleet/v4/server/mdm/scep/depot"
	"github.com/fleetdm/fleet/v4/server/service"
)

// initAppleMDMStorages constructs the three NanoMDM-backed storages used by
// the Apple MDM stack: MDM, DEP, and SCEP. Each call delegates to the
// MySQL datastore; failures go through initFatal. Returns nil values on
// the failure path so the function is safe when initFatal does not
// terminate (e.g., tests using a recorder).
func initAppleMDMStorages(mds *mysql.Datastore, initFatal func(err error, msg string)) (
	*mysql.NanoMDMStorage,
	*mysql.NanoDEPStorage,
	scepdepot.Depot,
) {
	mdmStorage, err := mds.NewMDMAppleMDMStorage()
	if err != nil {
		initFatal(err, "initialize mdm apple MySQL storage")
		return nil, nil, nil
	}

	depStorage, err := mds.NewMDMAppleDEPStorage()
	if err != nil {
		initFatal(err, "initialize Apple BM DEP storage")
		return nil, nil, nil
	}

	scepStorage, err := mds.NewSCEPDepot()
	if err != nil {
		initFatal(err, "initialize mdm apple scep storage")
		return nil, nil, nil
	}

	return mdmStorage, depStorage, scepStorage
}

// initAppleMDMCA returns the CA that issues Apple MDM identity certificates, from mdm.apple_ca_signer, and configures the configuration profile signer, from mdm.apple_profile_signer. caCert is only set for a CA that isn't the one stored in the database. Failures go through initFatal.
func initAppleMDMCA(ctx context.Context, mdmConfig *config.MDMConfig, ds fleet.MDMAssetRetriever, logger *slog.Logger, initFatal func(err error, msg string)) (ca mdmcrypto.CA, caCert *x509.Certificate) {
	caKMSSigner, err := mdmConfig.AppleCAKMSSigner()
	if err != nil {
		initFatal(err, "Apple MDM CA configuration")
		return nil, nil
	}
	var kmsCA *mdmcrypto.StaticCA
	if caKMSSigner != nil {
		kmsCA, err = newAppleMDMKMSCA(ctx, caKMSSigner)
		if err != nil {
			initFatal(err, "initialize Apple MDM CA in AWS KMS")
			return nil, nil
		}
		ca, caCert = kmsCA, kmsCA.Certificate()
		logger.InfoContext(ctx, "Apple MDM identity certificates are issued by a CA in AWS KMS",
			"kms_key_arn", caKMSSigner.KeyARN, "ca_subject", caCert.Subject.String())
		checkAppleMDMKMSCertExpiry(ctx, caCert, time.Now(), logger, "Apple MDM CA", "mdm.apple_ca_cert",
			"devices can't get identity certificates from it or check in with the ones it issued")
	} else {
		ca = mdmcrypto.NewDatastoreCA(ds)
	}

	profileKMSSigner, err := mdmConfig.AppleProfileKMSSigner()
	if err != nil {
		initFatal(err, "Apple MDM profile signer configuration")
		return nil, nil
	}
	switch {
	case profileKMSSigner == nil:
		mdmcrypto.SetProfileSigningCA(nil)
	case mdmConfig.AppleProfileSigner == "":
		// Profiles are signed by the Apple MDM CA.
		mdmcrypto.SetProfileSigningCA(kmsCA)
	default:
		profileCA, err := newAppleMDMKMSCA(ctx, profileKMSSigner)
		if err != nil {
			initFatal(err, "initialize Apple configuration profile signer in AWS KMS")
			return nil, nil
		}
		mdmcrypto.SetProfileSigningCA(profileCA)
		logger.InfoContext(ctx, "Apple configuration profiles are signed by a key in AWS KMS",
			"kms_key_arn", profileKMSSigner.KeyARN, "signer_subject", profileCA.Certificate().Subject.String())
		checkAppleMDMKMSCertExpiry(ctx, profileCA.Certificate(), time.Now(), logger, "Apple configuration profile signing", "mdm.apple_profile_signer_cert",
			"devices might not install the configuration profiles it signs")
	}

	return ca, caCert
}

/*
checkAppleMDMCASCEP logs at startup when the Apple MDM CA can't serve SCEP enrollment of MDM identities: the aws_kms CA, or a CA stored in the database that doesn't have an RSA key. The SCEP endpoint refuses those requests, but Fleet still sends SCEP enrollment profiles and SCEP certificate renewals unless the app config turns SCEP off, so it warns, naming the settings to turn on, when they're off.

It only reads the app config at startup, so it doesn't follow later changes to those settings.
*/
func checkAppleMDMCASCEP(ctx context.Context, ca mdmcrypto.CA, appCfg *fleet.AppConfig, logger *slog.Logger) {
	if ca == nil || appCfg == nil {
		return
	}
	_, signer, err := ca.KeyPair(ctx)
	if err != nil || mdmcrypto.SupportsSCEP(signer) {
		// Not finding the CA stored in the database is fine here: it's created when Apple MDM is turned on.
		return
	}
	reason := "the Apple MDM CA stored in the database does not have an RSA key"
	if _, ok := ca.(*mdmcrypto.StaticCA); ok {
		reason = "the Apple MDM CA is in AWS KMS, which can't decrypt SCEP requests"
	}
	if appCfg.MDM.IsAppleMDMSCEPBlocked() {
		logger.InfoContext(ctx, "Apple MDM SCEP enrollment is disabled because "+reason+", devices enroll with ACME")
		return
	}
	logger.WarnContext(ctx, "Apple MDM SCEP enrollment is refused because "+reason+", but SCEP isn't turned off, so Fleet still sends SCEP enrollment profiles and SCEP certificate renewals, which fail. Turn on mdm.apple_require_hardware_attestation and mdm.only_allow_apple_business_enrollment in the app config (controls in GitOps) so that devices enroll and renew with ACME. With those settings on, hosts that can't use ACME (such as Intel Macs) or aren't in Apple Business can't enroll or renew.")
}

// appleMDMKMSCertExpiryWarning is how long before the certificate of a configured AWS KMS signer expires that Fleet starts warning at startup, the same threshold fleetctl get mdm-apple uses.
const appleMDMKMSCertExpiryWarning = 30 * 24 * time.Hour

/*
checkAppleMDMKMSCertExpiry logs an error if the certificate of a configured AWS KMS signer (the Apple MDM CA or the configuration profile signer, named by what and setting) isn't valid yet or has expired, and a warning if it expires soon. impact says what fails while the certificate isn't valid.

It never fails: what the certificate is used for stops working, but the rest of Fleet doesn't. The certificate is read once, so a renewed certificate is picked up on restart.
*/
func checkAppleMDMKMSCertExpiry(ctx context.Context, cert *x509.Certificate, now time.Time, logger *slog.Logger, what, setting, impact string) {
	switch {
	case now.Before(cert.NotBefore):
		logger.ErrorContext(ctx, what+" certificate ("+setting+") is not valid yet, "+impact+" until it is",
			"not_before", cert.NotBefore)
	case now.After(cert.NotAfter):
		logger.ErrorContext(ctx, what+" certificate ("+setting+") has expired, "+impact+" until Fleet is restarted with a renewed certificate",
			"not_after", cert.NotAfter)
	case cert.NotAfter.Sub(now) < appleMDMKMSCertExpiryWarning:
		logger.WarnContext(ctx, what+" certificate ("+setting+") expires soon, renew it and restart Fleet with the new certificate",
			"not_after", cert.NotAfter)
	}
}

// newAppleMDMKMSCA returns a CA whose private key is the configured AWS KMS key, checking that the key can sign and matches the configured certificate.
func newAppleMDMKMSCA(ctx context.Context, cfg *config.AppleKMSSigner) (*mdmcrypto.StaticCA, error) {
	signer, err := awskms.NewFromARN(ctx, cfg.KeyARN, cfg.STSAssumeRoleARN, cfg.STSExternalID)
	if err != nil {
		return nil, err
	}
	ca, err := mdmcrypto.NewStaticCA(cfg.Certificate, signer)
	if err != nil {
		return nil, err
	}
	// kms:GetPublicKey and kms:Sign are separate permissions, so check signing now rather than at the first certificate or profile.
	if err := ca.CheckSignature(); err != nil {
		return nil, err
	}
	return ca, nil
}

// apnsExpiryWarning is how long before the push certificate expires that Fleet starts warning at startup, the same threshold fleetctl get mdm-apple uses.
const apnsExpiryWarning = 30 * 24 * time.Hour

// newAppleAPNsKMSSigner returns the signer of the push certificate's AWS KMS key. It's a variable so tests can use a fake KMS.
var newAppleAPNsKMSSigner = func(ctx context.Context, cfg *config.AppleKMSSigner) (crypto.Signer, error) {
	return awskms.NewFromARN(ctx, cfg.KeyARN, cfg.STSAssumeRoleARN, cfg.STSExternalID)
}

/*
initAppleMDMAPNsIdentity sets the Apple MDM push (APNs) identity from mdm.apple_apns_signer. With the default (database) the push certificate and key stored in the database are used and nothing is done.

With aws_kms, the push certificate comes from the configuration and its private key is the AWS KMS key. Fleet fails to start (initFatal) if the key can't be used, isn't an RSA SIGN_VERIFY key, doesn't match the certificate, or can't sign. An expired certificate is only logged, so that the rest of Fleet keeps working. The certificate is read once: a renewed certificate is picked up on restart.
*/
func initAppleMDMAPNsIdentity(ctx context.Context, mdmConfig *config.MDMConfig, ds fleet.MDMAssetRetriever, logger *slog.Logger, initFatal func(err error, msg string)) {
	kmsSigner, err := mdmConfig.AppleAPNsKMSSigner()
	if err != nil {
		initFatal(err, "Apple MDM APNs configuration")
		return
	}
	if kmsSigner == nil {
		assets.SetAPNSIdentity(nil)
		return
	}

	id, err := newAppleMDMAPNsIdentity(ctx, kmsSigner, logger)
	if err != nil {
		initFatal(err, "initialize Apple MDM APNs identity in AWS KMS")
		return
	}
	assets.SetAPNSIdentity(id)
	cert := id.Certificate()
	logger.InfoContext(ctx, "Apple MDM push (APNs) certificate is managed in the server configuration and signed with a key in AWS KMS",
		"kms_key_arn", kmsSigner.KeyARN, "topic", id.Topic(), "serial_number", cert.SerialNumber.String(), "not_after", cert.NotAfter)

	checkAppleMDMAPNsExpiry(ctx, cert, time.Now(), logger)
	checkAppleMDMAPNsDatabaseCert(ctx, id, ds, logger)
}

// newAppleMDMAPNsIdentity returns the push identity of the configured certificate and KMS key, after checking that the key matches the certificate and can sign.
func newAppleMDMAPNsIdentity(ctx context.Context, cfg *config.AppleKMSSigner, logger *slog.Logger) (*assets.APNSIdentity, error) {
	signer, err := newAppleAPNsKMSSigner(ctx, cfg)
	if err != nil {
		return nil, err
	}
	id, err := assets.NewAPNSIdentity(cfg.Certificate, signer, logger.With("component", "apple-mdm-push"))
	if err != nil {
		return nil, err
	}
	// kms:GetPublicKey and kms:Sign are separate permissions, so check signing now rather than at the first push.
	if err := id.CheckSignature(); err != nil {
		return nil, err
	}
	return id, nil
}

// checkAppleMDMAPNsExpiry logs an error if the push certificate has expired, and a warning if it expires soon. It never fails: pushes stop working with an expired certificate, but the rest of Fleet doesn't.
func checkAppleMDMAPNsExpiry(ctx context.Context, cert *x509.Certificate, now time.Time, logger *slog.Logger) {
	switch {
	case now.After(cert.NotAfter):
		logger.ErrorContext(ctx, "Apple MDM push (APNs) certificate has expired, pushes to Apple devices will fail until it is renewed in Apple's Push Certificates Portal and Fleet is restarted with the new certificate",
			"not_after", cert.NotAfter)
	case cert.NotAfter.Sub(now) < apnsExpiryWarning:
		logger.WarnContext(ctx, "Apple MDM push (APNs) certificate expires soon, renew it in Apple's Push Certificates Portal and restart Fleet with the new certificate",
			"not_after", cert.NotAfter)
	}
}

/*
checkAppleMDMAPNsDatabaseCert logs when the database still holds a push certificate, from an earlier setup with the default database signer, since it's ignored. It logs an error if that certificate's topic differs, because devices enrolled with that topic no longer get pushes.

If the topic is the configured one, it logs a warning: the push key stored next to that certificate is a second, exportable copy of the push identity, encrypted only with server.private_key, and it becomes live again if mdm.apple_apns_signer is set back to database or Fleet is rolled back to an image without aws_kms. Those rows should be deleted.
*/
func checkAppleMDMAPNsDatabaseCert(ctx context.Context, id *assets.APNSIdentity, ds fleet.MDMAssetRetriever, logger *slog.Logger) {
	dbCert, err := assets.X509Cert(ctx, ds, fleet.MDMAssetAPNSCert)
	if err != nil {
		if !fleet.IsNotFound(err) {
			logger.WarnContext(ctx, "reading the APNs certificate stored in the database to compare it with the configured one", "err", err)
		}
		return
	}
	dbTopic, err := cryptoutil.TopicFromCert(dbCert)
	switch {
	case err != nil:
		logger.WarnContext(ctx, "the APNs certificate stored in the database is ignored because mdm.apple_apns_signer is aws_kms, and it has no valid topic", "err", err)
	case dbTopic != id.Topic():
		logger.ErrorContext(ctx, "the APNs certificate stored in the database has a different topic than the configured one, devices enrolled with the stored certificate's topic won't receive pushes",
			"stored_topic", dbTopic, "configured_topic", id.Topic())
	default:
		logger.WarnContext(ctx, "the APNs certificate stored in the database is ignored because mdm.apple_apns_signer is aws_kms, but it has the configured topic, so the APNs key stored with it is a second, exportable copy of the push identity: delete the apns_cert and apns_key rows from mdm_config_assets",
			"topic", dbTopic, "not_after", dbCert.NotAfter)
	}
}

/*
ensureAppleMDMDatabaseCA creates the Apple MDM CA stored in the database when mdm.apple_apns_signer is aws_kms and it doesn't exist yet. With the default database signer it does nothing, since that CA is created when Apple MDM is turned on with the CSR flow, which aws_kms turns off.

That CA is still needed with aws_kms: it decrypts escrowed secrets such as FileVault keys, and it's the default issuing CA (mdm.apple_ca_signer database). It's created the same way the CSR flow creates it. If another Fleet instance creates it at the same time, its CA is kept.
*/
func ensureAppleMDMDatabaseCA(ctx context.Context, cfg config.FleetConfig, ds fleet.Datastore, logger *slog.Logger, initFatal func(err error, msg string)) {
	if cfg.MDM.IsAppleAPNsSignerInDatabase() {
		return
	}
	names := []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}
	_, err := ds.GetAllMDMConfigAssetsByName(ctxdb.RequirePrimary(ctx, true), names, nil)
	switch {
	case err == nil:
		return
	case errors.Is(err, mysql.ErrPartialResult):
		initFatal(err, "only one of the Apple MDM CA certificate and key is stored in the database")
		return
	case !fleet.IsNotFound(err):
		initFatal(err, "reading Apple MDM CA from database")
		return
	}

	caCert, caKey, err := apple_mdm.NewSCEPCACertKey()
	if err != nil {
		initFatal(err, "generate Apple MDM CA certificate and key")
		return
	}
	err = ds.InsertMDMConfigAssets(ctx, []fleet.MDMConfigAsset{ // nolint:nilaway // serve exits before this when initRedis returns a nil ds
		{Name: fleet.MDMAssetCACert, Value: certificate.EncodeCertPEM(caCert)},
		{Name: fleet.MDMAssetCAKey, Value: certificate.EncodePrivateKeyPEM(caKey)},
	}, nil)
	if err != nil {
		if mysql.IsDuplicate(err) {
			logger.InfoContext(ctx, "Apple MDM CA was created in the database by another Fleet instance")
			return
		}
		initFatal(err, "inserting Apple MDM CA")
		return
	}
	logger.InfoContext(ctx, "created the Apple MDM CA in the database, because mdm.apple_apns_signer is aws_kms and the CSR flow that creates it is turned off")
}

// initAppleMDMPushService chooses the push service implementation: a no-op
// pusher when FLEET_DEV_MDM_APPLE_DISABLE_PUSH=1 (development mode), or a
// real APNs pusher built around the NanoMDM storage in all other cases.
// apnsPushExpiration drives the apns-expiration header so APNs stores and
// retries delivery to offline devices; zero or negative omits the header,
// leaving delivery to Apple's undocumented default storage policy.
func initAppleMDMPushService(mdmStorage *mysql.NanoMDMStorage, apnsPushExpiration time.Duration, logger *slog.Logger) push.Pusher {
	if dev_mode.Env("FLEET_DEV_MDM_APPLE_DISABLE_PUSH") == "1" {
		return nopPusher{}
	}
	nanoMDMLogger := service.NewNanoMDMLogger(logger.With("component", "apple-mdm-push"))

	opts := []nanopush.Option{
		// keep the fleethttp client: it preserves proxy support and sane
		// timeouts that nanopush's default bare transport does not have
		nanopush.WithNewClient(func(cert *tls.Certificate) (*http.Client, error) {
			return fleethttp.NewClient(fleethttp.WithTLSClientConfig(&tls.Config{
				Certificates: []tls.Certificate{*cert},
				MinVersion:   tls.VersionTLS12, // Apple APNs requires TLS 1.2+
			})), nil
		}),
	}

	if apnsPushExpiration > 0 {
		opts = append(opts, nanopush.WithExpiration(apnsPushExpiration))
	} else {
		logger.WarnContext(context.Background(),
			"mdm.apple_apns_push_expiration is zero or negative; pushes are sent without an apns-expiration header and APNs may not retry delivery to offline devices")
	}

	devPushServer := dev_mode.Env("FLEET_DEV_MDM_APPLE_PUSH_SERVER_URL")
	if devPushServer != "" {
		logger.InfoContext(context.Background(), "using dev push server URL", "url", devPushServer)
		opts = append(opts, nanopush.WithPushServerURL(devPushServer))
	}

	pushProviderFactory := nanopush.NewFactory(opts...)
	pusher := nanomdm_pushsvc.New(mdmStorage, mdmStorage, pushProviderFactory, nanoMDMLogger)
	// retry transient push failures in-process; the legacy per-minute
	// pusher cron was the de facto retry before its removal
	return apple_mdm.NewRetryingPusher(pusher, logger.With("component", "apple-mdm-push-retry"))
}

// checkMDMAssetsExist reports whether the named MDM config assets exist in
// the datastore. Returns false (without error) when assets are missing
// entirely or partially — both are valid "not configured yet" states for
// the caller. Other datastore errors are surfaced.
func checkMDMAssetsExist(ctx context.Context, ds fleet.Datastore, names []fleet.MDMAssetName) (bool, error) {
	_, err := ds.GetAllMDMConfigAssetsByName(ctx, names, nil)
	if err != nil {
		if fleet.IsNotFound(err) || errors.Is(err, mysql.ErrPartialResult) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

/*
appleMDMEnabledAndConfigured reports whether the MDM assets Apple MDM needs (see appleMDMEnabledAssets) are stored in the database, which is what mdm.enabled_and_configured is set to at startup.

With mdm.apple_apns_signer aws_kms this reads the primary: the CA may have just been created there by ensureAppleMDMDatabaseCA, a read replica may not have it yet, and this check is the only thing that turns Apple MDM on in that mode, so a lagging replica would save the app config with Apple MDM off. With the default database signer it reads the same way as before, since the APNs certificate upload turns Apple MDM on.
*/
func appleMDMEnabledAndConfigured(ctx context.Context, ds fleet.Datastore, mdmConfig config.MDMConfig) (bool, error) {
	if !mdmConfig.IsAppleAPNsSignerInDatabase() {
		ctx = ctxdb.RequirePrimary(ctx, true)
	}
	return checkMDMAssetsExist(ctx, ds, appleMDMEnabledAssets(mdmConfig))
}

// appleMDMEnabledAssets returns the MDM assets that must be stored in the database for Apple MDM to be enabled and configured: the CA and the push certificate and key, or only the CA when the push identity comes from the server configuration (mdm.apple_apns_signer aws_kms, set up at startup by initAppleMDMAPNsIdentity).
func appleMDMEnabledAssets(mdmConfig config.MDMConfig) []fleet.MDMAssetName {
	if !mdmConfig.IsAppleAPNsSignerInDatabase() {
		return []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}
	}
	return []fleet.MDMAssetName{
		fleet.MDMAssetCACert,
		fleet.MDMAssetCAKey,
		fleet.MDMAssetAPNSKey,
		fleet.MDMAssetAPNSCert,
	}
}

// checkSilentMigrationEnrollmentProfile logs an error when FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE is set but the
// renewal cron can't place a per-host SCEP challenge in it, so the misconfiguration shows up before renewals are due.
func checkSilentMigrationEnrollmentProfile(ctx context.Context, ds fleet.Datastore, logger *slog.Logger) {
	encoded := os.Getenv("FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE")
	if encoded == "" {
		return
	}
	profile, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		logger.ErrorContext(ctx, "decoding FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE", "err", err)
		return
	}
	var staticChallenge string
	assets, err := ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetSCEPChallenge}, nil) // nolint:nilaway // serve exits before this when initRedis returns a nil ds
	switch {
	case err == nil:
		staticChallenge = string(assets[fleet.MDMAssetSCEPChallenge].Value)
	case !fleet.IsNotFound(err):
		logger.ErrorContext(ctx, "loading SCEP challenge to check FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE", "err", err)
		return
	}
	if _, err := apple_mdm.SilentMigrationRenewalProfile(profile, staticChallenge); err != nil {
		logger.ErrorContext(ctx, "FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE can't be used for SCEP renewals", "err", err)
	}
}

// reconcileAppleMDMAPNsAndSCEPAssets reconciles APNs and SCEP cert/key
// assets between the server configuration and the datastore. If either
// APNs or SCEP is configured, the function requires a server private key,
// inserts the configured certs and keys when the datastore has none, and
// warns when the datastore already has them. Validates that both APNs and
// SCEP are provided together when insert is required. No-op when neither
// is configured.
func reconcileAppleMDMAPNsAndSCEPAssets(
	ctx context.Context,
	cfg config.FleetConfig,
	ds fleet.Datastore,
	logger *slog.Logger,
	initFatal func(err error, msg string),
) {
	if !cfg.MDM.IsAppleAPNsSet() && !cfg.MDM.IsAppleSCEPSet() {
		return
	}
	if len(cfg.Server.PrivateKey) == 0 {
		initFatal(errors.New("inserting MDM APNs and SCEP assets"),
			"missing required private key. Learn how to configure the private key here: https://fleetdm.com/learn-more-about/fleet-server-private-key")
		return
	}

	// First check if the APNs and SCEP assets are already in the database
	// and only insert config values if they're not already present.
	toInsert := make(map[fleet.MDMAssetName]struct{}, 4)

	// APNs assets. With mdm.apple_apns_signer aws_kms the push certificate comes from its own settings and is never stored, and SCEP is imported on its own.
	apnsInDatabase := cfg.MDM.IsAppleAPNsSignerInDatabase()
	if apnsInDatabase {
		found, err := checkMDMAssetsExist(ctx, ds, []fleet.MDMAssetName{fleet.MDMAssetAPNSCert, fleet.MDMAssetAPNSKey})
		switch {
		case err != nil:
			initFatal(err, "reading APNs assets from database")
			return
		case !found:
			toInsert[fleet.MDMAssetAPNSCert] = struct{}{}
			toInsert[fleet.MDMAssetAPNSKey] = struct{}{}
		default:
			logger.WarnContext(ctx,
				"Your server already has stored APNs certificates. Fleet will ignore any certificates provided via environment variables when this happens.")
		}
	}

	// SCEP assets.
	found, err := checkMDMAssetsExist(ctx, ds, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	switch {
	case err != nil:
		initFatal(err, "reading SCEP assets from database")
		return
	case !found:
		toInsert[fleet.MDMAssetCACert] = struct{}{}
		toInsert[fleet.MDMAssetCAKey] = struct{}{}
	default:
		logger.WarnContext(ctx,
			"Your server already has stored SCEP certificates. Fleet will ignore any certificates provided via environment variables when this happens.")
	}

	if len(toInsert) == 0 {
		return
	}

	cfg.MDM.ValidateAppleAPNSAndSCEPPair(initFatal)

	var apnsCertPEM, apnsKeyPEM []byte
	if apnsInDatabase {
		_, apnsCertPEM, apnsKeyPEM, err = cfg.MDM.AppleAPNs()
		if err != nil {
			initFatal(err, "parse Apple APNs certificate and key from config")
			return
		}
	}
	_, appleSCEPCertPEM, appleSCEPKeyPEM, err := cfg.MDM.AppleSCEP()
	if err != nil {
		initFatal(err, "load Apple SCEP certificate and key from config")
		return
	}

	var args []fleet.MDMConfigAsset
	for name := range toInsert {
		switch name {
		case fleet.MDMAssetAPNSCert:
			args = append(args, fleet.MDMConfigAsset{Name: name, Value: apnsCertPEM})
		case fleet.MDMAssetAPNSKey:
			args = append(args, fleet.MDMConfigAsset{Name: name, Value: apnsKeyPEM})
		case fleet.MDMAssetCACert:
			args = append(args, fleet.MDMConfigAsset{Name: name, Value: appleSCEPCertPEM})
		case fleet.MDMAssetCAKey:
			args = append(args, fleet.MDMConfigAsset{Name: name, Value: appleSCEPKeyPEM})
		}
	}

	if err := ds.InsertMDMConfigAssets(ctx, args, nil); err != nil {
		if mysql.IsDuplicate(err) {
			// We already checked for existing assets so we should never hit a
			// duplicate key error here; log just in case.
			logger.DebugContext(ctx, "unexpected duplicate key error inserting MDM APNs and SCEP assets")
			return
		}
		initFatal(err, "inserting MDM APNs and SCEP assets")
		return
	}
}

// reconcileAppleMDMABMAssets reconciles Apple Business Manager (ABM)
// assets between the server configuration and the datastore. Similar shape
// to reconcileAppleMDMAPNsAndSCEPAssets but also inserts a freshly-created
// ABM token row on first setup so the apple_mdm_dep_profile_assigner cron
// can backfill it. No-op when ABM is not configured.
func reconcileAppleMDMABMAssets(
	ctx context.Context,
	cfg config.FleetConfig,
	ds fleet.Datastore,
	logger *slog.Logger,
	initFatal func(err error, msg string),
) {
	if !cfg.MDM.IsAppleBMSet() {
		return
	}
	if len(cfg.Server.PrivateKey) == 0 {
		initFatal(errors.New("inserting MDM ABM assets"),
			"missing required private key. Learn how to configure the private key here: https://fleetdm.com/learn-more-about/fleet-server-private-key")
		return
	}

	appleBM, err := cfg.MDM.AppleBM()
	if err != nil {
		initFatal(err, "parse Apple BM token, certificate and key from config")
		return
	}

	toInsert := make([]fleet.MDMConfigAsset, 0, 2)

	found, err := checkMDMAssetsExist(ctx, ds, []fleet.MDMAssetName{fleet.MDMAssetABMKey, fleet.MDMAssetABMCert})
	switch {
	case err != nil:
		initFatal(err, "reading ABM assets from database")
		return
	case !found:
		toInsert = append(toInsert,
			fleet.MDMConfigAsset{Name: fleet.MDMAssetABMKey, Value: appleBM.KeyPEM},
			fleet.MDMConfigAsset{Name: fleet.MDMAssetABMCert, Value: appleBM.CertPEM},
		)
	default:
		logger.WarnContext(ctx,
			"Your server already has stored ABM certificates and token. Fleet will ignore any certificates provided via environment variables when this happens.")
	}

	if len(toInsert) == 0 {
		return
	}

	err = ds.InsertMDMConfigAssets(ctx, toInsert, nil)
	switch {
	case err != nil && mysql.IsDuplicate(err):
		// We already checked for existing assets so we should never hit a
		// duplicate key error here; log just in case.
		logger.DebugContext(ctx, "unexpected duplicate key error inserting ABM assets")
		return
	case err != nil:
		initFatal(err, "inserting ABM assets")
		return
	}

	// Insert the ABM token without any metadata; it'll be picked up by the
	// apple_mdm_dep_profile_assigner cron and backfilled. 2000-01-01 is our
	// "zero value" for time.
	if _, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		EncryptedToken: appleBM.EncryptedToken,
		RenewAt:        time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		initFatal(err, "save ABM token")
	}
}
