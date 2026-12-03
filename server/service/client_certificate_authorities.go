package service

import "github.com/fleetdm/fleet/v4/server/fleet"

// GetCertificateAuthoritiesSpec fetches the certificate authorities stored on the server
func (c *Client) GetCertificateAuthoritiesSpec(includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
	verb, path := "GET", "/api/latest/fleet/spec/certificate_authorities"
	var responseBody getCertificateAuthoritiesSpecResponse
	query := ""
	if includeSecrets {
		query = "include_secrets=true"
	}
	err := c.authenticatedRequestWithQuery(nil, verb, path, &responseBody, query)
	return responseBody.CertificateAuthorities, err
}

// ApplyCertificateAuthoritiesSpec applies the certificate authorities, and logs each CA that it changed, or would change in a dry run.
func (c *Client) ApplyCertificateAuthoritiesSpec(groupedCAs fleet.GroupedCertificateAuthorities, specOpts fleet.ApplySpecOptions, opts fleet.BatchApplyCertificateAuthoritiesOpts, logFn func(format string, args ...any)) error {
	req := batchApplyCertificateAuthoritiesRequest{
		CertificateAuthorities: groupedCAs,
		DryRun:                 specOpts.DryRun,
		SkipDeletes:            opts.SkipDeletes,
	}
	verb, path := "POST", "/api/latest/fleet/spec/certificate_authorities"
	var responseBody batchApplyCertificateAuthoritiesResponse
	if err := c.authenticatedRequestWithQuery(req, verb, path, &responseBody, specOpts.RawQuery()); err != nil {
		return err
	}
	logCertificateAuthorityChanges(logFn, responseBody.CertificateAuthorityChanges, specOpts.DryRun)
	return nil
}

// logCertificateAuthorityChanges prints one message per CA, like logSoftwareDeletions does for software.
func logCertificateAuthorityChanges(logFn func(format string, args ...any), changes fleet.CertificateAuthorityChanges, dryRun bool) {
	wouldve := ""
	if dryRun {
		wouldve = "would've "
	}
	for _, ca := range changes.Deleted {
		logFn("[-] %sdeleted certificate authority %q (%s)\n", wouldve, ca.Name, ca.Type)
	}
	for _, ca := range changes.Added {
		logFn("[+] %sadded certificate authority %q (%s)\n", wouldve, ca.Name, ca.Type)
	}
	for _, ca := range changes.Updated {
		logFn("[+] %supdated certificate authority %q (%s)\n", wouldve, ca.Name, ca.Type)
	}
}

// GetCertificateAuthorities fetches the list of certificate authorities
func (c *Client) GetCertificateAuthorities() ([]*fleet.CertificateAuthoritySummary, error) {
	verb, path := "GET", "/api/latest/fleet/certificate_authorities"
	var responseBody listCertificateAuthoritiesResponse
	err := c.authenticatedRequest(nil, verb, path, &responseBody)
	return responseBody.CertificateAuthorities, err
}
