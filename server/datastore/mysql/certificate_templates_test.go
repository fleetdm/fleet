package mysql

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestCertificates(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"CreateCertificateTemplate", testCreateCertificateTemplate},
		{"GetCertificateTemplateById", testGetCertificateTemplateByID},
		{"GetCertificateTemplatesByIdsAndTeam", testGetCertificateTemplatesByIdsAndTeam},
		{"GetCertificateTemplatesByTeamID", testGetCertificateTemplatesByTeamID},
		{"DeleteCertificateTemplate", testDeleteCertificateTemplate},
		{"BatchUpsertCertificates", testBatchUpsertCertificates},
		{"BatchDeleteCertificateTemplates", testBatchDeleteCertificateTemplates},
		{"GetHostCertificateTemplates", testGetHostCertificateTemplates},
		{"GetCertificateTemplateForHost", testGetCertificateTemplateForHost},
		{"GetHostCertificateTemplateRecord", testGetHostCertificateTemplateRecord},
		{"ResendHostCertificateTemplate", testResendHostCertificateTemplate},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			c.fn(t, ds)
		})
	}
}

func testCreateCertificateTemplate(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var teamID, caID uint
	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"Create certificate template",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID
			},
			func(t *testing.T, ds *Datastore) {
				certTemplate := &fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				savedTemplate, err := ds.CreateCertificateTemplate(ctx, certTemplate)
				require.NoError(t, err)
				require.NotNil(t, savedTemplate)

				require.NotZero(t, savedTemplate.ID)
				require.Equal(t, certTemplate.Name, savedTemplate.Name)
				require.Equal(t, certTemplate.CertificateAuthorityID, savedTemplate.CertificateAuthorityId)
				require.Equal(t, certTemplate.SubjectName, savedTemplate.SubjectName)
			},
		},
		{
			"Certificate template exists, fails to create",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificate
				certificateTemplate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				_, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
			},
			func(t *testing.T, ds *Datastore) {
				certTemplate := &fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Another Subject ",
				}
				savedTemplate, err := ds.CreateCertificateTemplate(ctx, certTemplate)
				require.Error(t, err)
				require.Nil(t, savedTemplate)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testGetCertificateTemplateByID(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	var teamID, caID uint
	var err error
	var certificateTemplateID uint
	var hostUUID string
	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"No existing certificate template",
			func(ds *Datastore) {},
			func(t *testing.T, ds *Datastore) {
				_, err = ds.GetCertificateTemplateById(ctx, 0)
				require.Error(t, err)
			},
		},
		{
			"Get existing certificate template",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificates
				certificateTemplate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				res, err := ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
				lastID, err := res.LastInsertId()
				require.NoError(t, err)
				certificateTemplateID = uint(lastID) //nolint:gosec
			},
			func(t *testing.T, ds *Datastore) {
				template, err := ds.GetCertificateTemplateById(ctx, certificateTemplateID)
				require.NoError(t, err)
				require.Equal(t, certificateTemplateID, template.ID)
			},
		},
		{
			"Template with pending host certificate template",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Create a test host
				host := &fleet.Host{
					UUID:     "test-host-uuid-2",
					TeamID:   &teamID,
					Platform: "android",
				}
				_, err = ds.NewHost(context.Background(), host)
				require.NoError(t, err)
				hostUUID = host.UUID

				// Insert initial certificates
				certificateTemplate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				res, err := ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
				lastID, err := res.LastInsertId()
				require.NoError(t, err)
				certificateTemplateID = uint(lastID) //nolint:gosec

				_, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, status, name) VALUES (?, ?, ?, ?, ?)",
					host.UUID,
					certificateTemplateID,
					"fleet-challenge",
					fleet.CertificateTemplateDelivered,
					certificateTemplate.Name,
				)
				require.NoError(t, err)
			},
			func(t *testing.T, ds *Datastore) {
				// GetCertificateTemplateById should return template data without host-specific fields
				template, err := ds.GetCertificateTemplateById(ctx, certificateTemplateID)
				require.NoError(t, err)
				require.Equal(t, certificateTemplateID, template.ID)

				// GetCertificateTemplateByIdForHost should return host-specific data
				templateForHost, err := ds.GetCertificateTemplateByIdForHost(ctx, certificateTemplateID, hostUUID)
				require.NoError(t, err)
				require.Equal(t, certificateTemplateID, templateForHost.ID)
				require.Equal(t, fleet.CertificateTemplateDelivered, templateForHost.Status)
				require.Equal(t, "fleet-challenge", *templateForHost.FleetChallenge)
				require.Equal(t, "test-challenge", *templateForHost.SCEPChallenge)

				// GetCertificateTemplateByIdForHost should return notFound for a host without a host_certificate_template record
				_, err = ds.GetCertificateTemplateByIdForHost(ctx, certificateTemplateID, "non-existent-host-uuid")
				require.Error(t, err)
				require.True(t, fleet.IsNotFound(err), "expected notFound error, got: %v", err)
			},
		},
		{
			"Template with verified host certificate template",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Create a test host
				host := &fleet.Host{
					UUID:     "test-host-uuid-2",
					TeamID:   &teamID,
					Platform: "android",
				}
				_, err = ds.NewHost(context.Background(), host)
				require.NoError(t, err)
				hostUUID = host.UUID

				// Insert initial certificates
				certificateTemplate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				res, err := ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
				lastID, err := res.LastInsertId()
				require.NoError(t, err)
				certificateTemplateID = uint(lastID) //nolint:gosec

				_, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, status, name) VALUES (?, ?, ?, ?, ?)",
					host.UUID,
					certificateTemplateID,
					"challenge",
					fleet.CertificateTemplateVerified,
					certificateTemplate.Name,
				)
				require.NoError(t, err)
			},
			func(t *testing.T, ds *Datastore) {
				// GetCertificateTemplateById should return template data without host-specific fields
				template, err := ds.GetCertificateTemplateById(ctx, certificateTemplateID)
				require.NoError(t, err)
				require.Equal(t, certificateTemplateID, template.ID)

				// GetCertificateTemplateByIdForHost should return host-specific data (challenges nil for verified status)
				templateForHost, err := ds.GetCertificateTemplateByIdForHost(ctx, certificateTemplateID, hostUUID)
				require.NoError(t, err)
				require.Equal(t, certificateTemplateID, templateForHost.ID)
				require.Equal(t, fleet.CertificateTemplateVerified, templateForHost.Status)
				require.Nil(t, templateForHost.FleetChallenge)
				require.Nil(t, templateForHost.SCEPChallenge)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testGetCertificateTemplatesByIdsAndTeam(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var teamID, erroneousId uint
	var IDs []uint
	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"No existing certificate template",
			func(ds *Datastore) {
				IDs = make([]uint, 0)
			},
			func(t *testing.T, ds *Datastore) {
				templates, err := ds.GetCertificateTemplatesByIdsAndTeam(ctx, IDs, 0)
				require.NoError(t, err)
				require.Len(t, templates, 0)
			},
		},
		{
			"Get existing certificate template",
			func(ds *Datastore) {
				// Create test team 1
				team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team 1"})
				require.NoError(t, err)
				teamID = team1.ID

				// Create test team 2
				team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team 2"})
				require.NoError(t, err)

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID := ca.ID

				// team 1 certificate
				certificateTemplate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				res, err := ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
				lastID, err := res.LastInsertId()
				require.NoError(t, err)
				certificateTemplateID := uint(lastID) //nolint:gosec
				IDs = append(IDs, certificateTemplateID)

				// team 2 certificates
				certificateTemplate = fleet.CertificateTemplate{
					Name:                   "Cert2",
					TeamID:                 team2.ID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 2",
				}
				res, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
				lastID, err = res.LastInsertId()
				require.NoError(t, err)
				erroneousId = uint(lastID) //nolint:gosec
				IDs = append(IDs, erroneousId)
			},
			func(t *testing.T, ds *Datastore) {
				templates, err := ds.GetCertificateTemplatesByIdsAndTeam(ctx, IDs, teamID)
				require.NoError(t, err)
				require.Len(t, templates, 1)
				require.Equal(t, teamID, templates[0].TeamID)
				require.NotEqual(t, erroneousId, templates[0].ID)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testGetCertificateTemplatesByTeamID(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var teamID, caID uint
	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"No existing certificate templates for team",
			func(ds *Datastore) {},
			func(t *testing.T, ds *Datastore) {
				templates, _, err := ds.GetCertificateTemplatesByTeamID(ctx, 1, fleet.ListOptions{Page: 0, PerPage: 10})
				require.NoError(t, err)
				require.NotNil(t, templates, "expected empty slice, not nil (nil marshals to JSON null)")
				require.Len(t, templates, 0)
			},
		},
		{
			"Get existing certificate templates for team",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificates
				certificateTemplate1 := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				_, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate1.Name,
					certificateTemplate1.TeamID,
					certificateTemplate1.CertificateAuthorityID,
					certificateTemplate1.SubjectName,
				)
				require.NoError(t, err)

				certificateTemplate2 := fleet.CertificateTemplate{
					Name:                   "Cert2",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 2",
				}
				_, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate2.Name,
					certificateTemplate2.TeamID,
					certificateTemplate2.CertificateAuthorityID,
					certificateTemplate2.SubjectName,
				)
				require.NoError(t, err)
			},
			func(t *testing.T, ds *Datastore) {
				templates, _, err := ds.GetCertificateTemplatesByTeamID(ctx, teamID, fleet.ListOptions{Page: 0, PerPage: 10})
				require.NoError(t, err)
				require.Len(t, templates, 2)
			},
		},
		{
			"Pagination works",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificates
				for i := 1; i <= 5; i++ {
					certificateTemplate := fleet.CertificateTemplate{
						Name:                   fmt.Sprintf("Cert%d", i),
						TeamID:                 teamID,
						CertificateAuthorityID: caID,
						SubjectName:            fmt.Sprintf("CN=Test Subject %d", i),
					}
					_, err = ds.writer(ctx).ExecContext(ctx,
						"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
						certificateTemplate.Name,
						certificateTemplate.TeamID,
						certificateTemplate.CertificateAuthorityID,
						certificateTemplate.SubjectName,
					)
					require.NoError(t, err)
				}
			},
			func(t *testing.T, ds *Datastore) {
				// First page
				templates, meta, err := ds.GetCertificateTemplatesByTeamID(ctx, teamID, fleet.ListOptions{Page: 0, PerPage: 2, IncludeMetadata: true})
				require.NoError(t, err)
				require.Len(t, templates, 2)
				require.False(t, meta.HasPreviousResults)
				require.True(t, meta.HasNextResults)

				// Second page
				templates, meta, err = ds.GetCertificateTemplatesByTeamID(ctx, teamID, fleet.ListOptions{Page: 1, PerPage: 2, IncludeMetadata: true})
				require.NoError(t, err)
				require.Len(t, templates, 2)
				require.True(t, meta.HasPreviousResults)
				require.True(t, meta.HasNextResults)

				// Third page
				templates, meta, err = ds.GetCertificateTemplatesByTeamID(ctx, teamID, fleet.ListOptions{Page: 2, PerPage: 2, IncludeMetadata: true})
				require.NoError(t, err)
				require.Len(t, templates, 1)
				require.True(t, meta.HasPreviousResults)
				require.False(t, meta.HasNextResults)
			},
		},
		{
			"Get certificate templates for No team (team_id = 0)",
			func(ds *Datastore) {
				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificates
				for i := 0; i < 2; i++ {
					certificateTemplate1 := fleet.CertificateTemplate{
						Name:                   fmt.Sprintf("No Team Cert%d", i),
						TeamID:                 0,
						CertificateAuthorityID: caID,
						SubjectName:            fmt.Sprintf("CN=No Team Subject %d", i),
					}
					_, err = ds.writer(ctx).ExecContext(ctx,
						"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
						certificateTemplate1.Name,
						certificateTemplate1.TeamID,
						certificateTemplate1.CertificateAuthorityID,
						certificateTemplate1.SubjectName,
					)
					require.NoError(t, err)
				}
			},
			func(t *testing.T, ds *Datastore) {
				templates, meta, err := ds.GetCertificateTemplatesByTeamID(ctx, 0, fleet.ListOptions{Page: 0, PerPage: 10, IncludeMetadata: true})
				require.NoError(t, err)
				require.Len(t, templates, 2)
				require.Equal(t, uint(2), meta.TotalResults)

				for _, template := range templates {
					require.Contains(t, []string{"No Team Cert0", "No Team Cert1"}, template.Name)
				}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testDeleteCertificateTemplate(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var teamID, caID uint
	var certificateTemplateID uint
	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"Delete existing certificate template",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificate
				certificateTemplate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				result, err := ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificateTemplate.Name,
					certificateTemplate.TeamID,
					certificateTemplate.CertificateAuthorityID,
					certificateTemplate.SubjectName,
				)
				require.NoError(t, err)
				lastID, err := result.LastInsertId()
				require.NoError(t, err)
				certificateTemplateID = uint(lastID) //nolint:gosec
			},
			func(t *testing.T, ds *Datastore) {
				err := ds.DeleteCertificateTemplate(ctx, certificateTemplateID)
				require.NoError(t, err)

				var count int
				err = ds.writer(ctx).GetContext(ctx, &count, "SELECT COUNT(*) FROM certificate_templates WHERE id = ?", certificateTemplateID)
				require.NoError(t, err)
				require.Equal(t, 0, count)
			},
		},
		{
			"Delete non-existing certificate template",
			func(ds *Datastore) {},
			func(t *testing.T, ds *Datastore) {
				err := ds.DeleteCertificateTemplate(ctx, 0)
				require.Error(t, err)
				require.Equal(t, notFound("CertificateTemplate").WithID(0), err)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testBatchUpsertCertificates(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var teamID, caID uint
	var certificates []*fleet.CertificateTemplate

	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"Empty slice",
			func(ds *Datastore) {},
			func(t *testing.T, ds *Datastore) {
				// Test with empty slice
				teamsModified, err := ds.BatchUpsertCertificateTemplates(ctx, []*fleet.CertificateTemplate{})
				require.NoError(t, err)

				require.Empty(t, teamsModified)
			},
		},
		{
			"Create certificates",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID
			},
			func(t *testing.T, ds *Datastore) {
				certificates := []*fleet.CertificateTemplate{
					{
						Name:                   "Cert1",
						TeamID:                 teamID,
						CertificateAuthorityID: caID,
						SubjectName:            "CN=Test Subject 1",
					},
					{
						Name:                   "Cert2",
						TeamID:                 teamID,
						CertificateAuthorityID: caID,
						SubjectName:            "CN=Test Subject 2",
					},
				}

				teamsModified, err := ds.BatchUpsertCertificateTemplates(ctx, certificates)
				require.NoError(t, err)

				var count int
				err = ds.writer(ctx).GetContext(ctx, &count, "SELECT COUNT(*) FROM certificate_templates")
				require.NoError(t, err)
				require.Equal(t, 2, count)

				require.Len(t, teamsModified, 1)
				require.Equal(t, teamsModified[0], teamID)
			},
		},
		{
			"Upsert existing certificates",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificates
				certificate := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				_, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificate.Name,
					certificate.TeamID,
					certificate.CertificateAuthorityID,
					certificate.SubjectName,
				)
				require.NoError(t, err)
				certificates = []*fleet.CertificateTemplate{&certificate}
			},
			func(t *testing.T, ds *Datastore) {
				var count int
				err := ds.writer(ctx).GetContext(ctx, &count, "SELECT COUNT(*) FROM certificate_templates")
				require.NoError(t, err)
				require.Equal(t, 1, count)

				certificates[0].SubjectName = "Updated Subject"
				teamsModified, err := ds.BatchUpsertCertificateTemplates(ctx, certificates)
				require.NoError(t, err)

				err = ds.writer(ctx).GetContext(ctx, &count, "SELECT COUNT(*) FROM certificate_templates")
				require.NoError(t, err)
				require.Equal(t, 1, count)

				require.Len(t, teamsModified, 0)

				var subjectName string
				err = ds.writer(ctx).GetContext(ctx, &subjectName, "SELECT subject_name FROM certificate_templates WHERE name = ?", "Cert1")
				require.NoError(t, err)
				require.Equal(t, "CN=Test Subject 1", subjectName)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testBatchDeleteCertificateTemplates(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var teamID, caID uint
	var certificateTemplateIDs []uint

	testCases := []struct {
		name     string
		before   func(ds *Datastore)
		testFunc func(*testing.T, *Datastore)
	}{
		{
			"Empty slice",
			func(ds *Datastore) {},
			func(t *testing.T, ds *Datastore) {
				// Test with empty slice
				generateActivity, err := ds.BatchDeleteCertificateTemplates(ctx, []uint{})
				require.NoError(t, err)

				require.False(t, generateActivity)
			},
		},
		{
			"Delete existing certificates",
			func(ds *Datastore) {
				// Create a test team
				team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
				require.NoError(t, err)
				teamID = team.ID

				// Create a test certificate authority
				ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
					Type:      string(fleet.CATypeCustomSCEPProxy),
					Name:      ptr.String("Test SCEP CA"),
					URL:       ptr.String("http://localhost:8080/scep"),
					Challenge: ptr.String("test-challenge"),
				})
				require.NoError(t, err)
				caID = ca.ID

				// Insert initial certificates
				certificate1 := fleet.CertificateTemplate{
					Name:                   "Cert1",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 1",
				}
				res, err := ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificate1.Name,
					certificate1.TeamID,
					certificate1.CertificateAuthorityID,
					certificate1.SubjectName,
				)
				require.NoError(t, err)
				lastID1, err := res.LastInsertId()
				require.NoError(t, err)
				certificateTemplateIDs = append(certificateTemplateIDs, uint(lastID1)) //nolint:gosec

				certificate2 := fleet.CertificateTemplate{
					Name:                   "Cert2",
					TeamID:                 teamID,
					CertificateAuthorityID: caID,
					SubjectName:            "CN=Test Subject 2",
				}
				res, err = ds.writer(ctx).ExecContext(ctx,
					"INSERT INTO certificate_templates (name, team_id, certificate_authority_id, subject_name) VALUES (?, ?, ?, ?)",
					certificate2.Name,
					certificate2.TeamID,
					certificate2.CertificateAuthorityID,
					certificate2.SubjectName,
				)
				require.NoError(t, err)
				lastID2, err := res.LastInsertId()
				require.NoError(t, err)
				certificateTemplateIDs = append(certificateTemplateIDs, uint(lastID2)) //nolint:gosec
			},
			func(t *testing.T, ds *Datastore) {
				var count int
				err := ds.writer(ctx).GetContext(ctx, &count, "SELECT COUNT(*) FROM certificate_templates")
				require.NoError(t, err)
				require.Equal(t, 2, count)

				generateActivity, err := ds.BatchDeleteCertificateTemplates(ctx, certificateTemplateIDs)
				require.NoError(t, err)

				require.True(t, generateActivity)

				err = ds.writer(ctx).GetContext(ctx, &count, "SELECT COUNT(*) FROM certificate_templates")
				require.NoError(t, err)
				require.Equal(t, 0, count)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			tc.before(ds)

			tc.testFunc(t, ds)
		})
	}
}

func testGetHostCertificateTemplates(t *testing.T, ds *Datastore) {
	defer TruncateTables(t, ds)

	ctx := context.Background()

	h1 := test.NewHost(t, ds, "host_1", "127.0.0.1", "1", "1", time.Now())
	h2 := test.NewHost(t, ds, "host_2", "127.0.0.2", "2", "2", time.Now())

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Test Team"})
	require.NoError(t, err)

	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{h2.ID})))
	h2.TeamID = &team.ID

	// Create a test certificate authority
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)

	// Create some certificate templates
	ct1, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "AAA",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 1",
	})
	require.NoError(t, err)

	ct2, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "BBB",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 2",
	})
	require.NoError(t, err)

	ct3, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "CCC",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 3",
	})
	require.NoError(t, err)

	// Set the installation status on the certificate templates
	_, err = ds.writer(ctx).ExecContext(ctx,
		"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
		h2.UUID, ct1.ID, "test-challenge", fleet.OSSettingsVerified, fleet.MDMOperationTypeInstall, ct1.Name,
	)

	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, status, detail, operation_type, name) VALUES (?, ?, ?, ?, ?, ?, ?)",
		h2.UUID, ct2.ID, "test-challenge", fleet.OSSettingsFailed, "some error yooo", fleet.MDMOperationTypeInstall, ct2.Name,
	)
	require.NoError(t, err)

	// A template Fleet is retrying after a failure. Going through RetryHostCertificateTemplate
	// rather than writing the row directly keeps this honest about what a retry actually leaves
	// behind: an in-progress status carrying the failure detail and an incremented retry count.
	_, err = ds.writer(ctx).ExecContext(ctx,
		"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
		h2.UUID, ct3.ID, "test-challenge", fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeInstall, ct3.Name,
	)
	require.NoError(t, err)
	require.NoError(t, ds.RetryHostCertificateTemplate(ctx, h2.UUID, ct3.ID, "Network error during SCEP enrollment"))

	testCases := []struct {
		name string
		do   func(*testing.T, *Datastore)
	}{
		{
			"hostUUID is not provided",
			func(t *testing.T, ds *Datastore) {
				_, err := ds.GetHostCertificateTemplates(ctx, "")
				require.Error(t, err)
			},
		},

		{
			"No certificate templates found",
			func(t *testing.T, ds *Datastore) {
				templates, err := ds.GetHostCertificateTemplates(ctx, h1.UUID)
				require.NoError(t, err)
				require.Empty(t, templates)
			},
		},
		{
			"Returns the certificates available for the host",
			func(t *testing.T, datastore *Datastore) {
				templates, err := ds.GetHostCertificateTemplates(ctx, h2.UUID)
				require.NoError(t, err)
				require.Len(t, templates, 3)

				// Sort the templates by name to make results deterministic
				sort.Slice(templates, func(i, j int) bool { return templates[i].Name < templates[j].Name })

				require.Equal(t, ct1.Name, templates[0].Name)
				require.Equal(t, fleet.CertificateTemplateVerified, templates[0].Status)
				require.Equal(t, fleet.MDMOperationTypeInstall, templates[0].OperationType)
				require.EqualValues(t, 0, templates[0].RetryCount)

				require.Equal(t, ct2.Name, templates[1].Name)
				require.Equal(t, fleet.CertificateTemplateFailed, templates[1].Status)
				require.Equal(t, "some error yooo", *templates[1].Detail)
				require.Equal(t, fleet.MDMOperationTypeInstall, templates[1].OperationType)

				require.Equal(t, ct3.Name, templates[2].Name)
				require.Equal(t, fleet.CertificateTemplatePending, templates[2].Status)
				require.Equal(t, "Network error during SCEP enrollment", *templates[2].Detail)
				require.EqualValues(t, 1, templates[2].RetryCount)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.do(t, ds)
		})
	}
}

func testGetCertificateTemplateForHost(t *testing.T, ds *Datastore) {
	defer TruncateTables(t, ds)

	ctx := context.Background()

	// Create teams
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "Team 1"})
	require.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "Team 2"})
	require.NoError(t, err)

	// Create hosts
	h1 := test.NewHost(t, ds, "host_1", "127.0.0.1", "1", "1", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID})))
	h1.TeamID = &team1.ID

	h2 := test.NewHost(t, ds, "host_2", "127.0.0.2", "2", "2", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{h2.ID})))
	h2.TeamID = &team2.ID

	// Create certificate authority
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)

	// Create certificate templates
	ct1, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "Template1",
		TeamID:                 team1.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 1",
	})
	require.NoError(t, err)

	ct2, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "Template2",
		TeamID:                 team2.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 2",
	})
	require.NoError(t, err)

	// Create host_certificate_template record for h1 with ct1
	err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{
		{
			HostUUID:              h1.UUID,
			CertificateTemplateID: ct1.ID,
			FleetChallenge:        ptr.String("challenge-123"),
			Status:                fleet.CertificateTemplateDelivered,
			OperationType:         fleet.MDMOperationTypeInstall,
		},
	})
	require.NoError(t, err)

	testCases := []struct {
		name string
		do   func(*testing.T, *Datastore)
	}{
		{
			"Returns certificate template for host with host_certificate_template record",
			func(t *testing.T, ds *Datastore) {
				result, err := ds.GetCertificateTemplateForHost(ctx, h1.UUID, ct1.ID)
				require.NoError(t, err)
				require.NotNil(t, result)

				require.Equal(t, h1.UUID, result.HostUUID)
				require.Equal(t, ct1.ID, result.CertificateTemplateID)
				require.NotNil(t, result.FleetChallenge)
				require.Equal(t, "challenge-123", *result.FleetChallenge)
				require.NotNil(t, result.Status)
				require.Equal(t, fleet.CertificateTemplateDelivered, *result.Status)
				require.Equal(t, fleet.CAConfigAssetType(fleet.CATypeCustomSCEPProxy), result.CAType)
				require.Equal(t, "Test SCEP CA", result.CAName)
			},
		},
		{
			"Returns certificate template for host without host_certificate_template record",
			func(t *testing.T, ds *Datastore) {
				// h2 is in team2 which has ct2, but no host_certificate_template record exists
				result, err := ds.GetCertificateTemplateForHost(ctx, h2.UUID, ct2.ID)
				require.NoError(t, err)
				require.NotNil(t, result)

				require.Equal(t, h2.UUID, result.HostUUID)
				require.Equal(t, ct2.ID, result.CertificateTemplateID)
				require.Nil(t, result.FleetChallenge)
				require.Nil(t, result.Status)
				require.Equal(t, fleet.CAConfigAssetType(fleet.CATypeCustomSCEPProxy), result.CAType)
				require.Equal(t, "Test SCEP CA", result.CAName)
			},
		},
		{
			"Returns error when certificate template doesn't belong to host's team",
			func(t *testing.T, ds *Datastore) {
				// h1 is in team1, ct2 is in team2
				_, err := ds.GetCertificateTemplateForHost(ctx, h1.UUID, ct2.ID)
				require.Error(t, err)
			},
		},
		{
			"Returns error for non-existent host",
			func(t *testing.T, ds *Datastore) {
				_, err := ds.GetCertificateTemplateForHost(ctx, "non-existent-uuid", ct1.ID)
				require.Error(t, err)
			},
		},
		{
			"Returns error for non-existent certificate template",
			func(t *testing.T, ds *Datastore) {
				_, err := ds.GetCertificateTemplateForHost(ctx, h1.UUID, 99999)
				require.Error(t, err)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.do(t, ds)
		})
	}
}

func testGetHostCertificateTemplateRecord(t *testing.T, ds *Datastore) {
	defer TruncateTables(t, ds)

	ctx := context.Background()

	// Create team
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "Team 1"})
	require.NoError(t, err)

	// Create host
	h1 := test.NewHost(t, ds, "host_1", "127.0.0.1", "1", "1", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID})))
	h1.TeamID = &team1.ID

	// Create certificate authority
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)

	// Create certificate template
	ct1, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "Template1",
		TeamID:                 team1.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 1",
	})
	require.NoError(t, err)

	// Create host_certificate_template record
	err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{
		{
			HostUUID:              h1.UUID,
			CertificateTemplateID: ct1.ID,
			FleetChallenge:        ptr.String("challenge-123"),
			Status:                fleet.CertificateTemplateDelivered,
			OperationType:         fleet.MDMOperationTypeInstall,
			Name:                  "Template1",
		},
	})
	require.NoError(t, err)

	t.Run("Returns record when it exists", func(t *testing.T) {
		result, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct1.ID)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.Equal(t, h1.UUID, result.HostUUID)
		require.Equal(t, ct1.ID, result.CertificateTemplateID)
		require.NotNil(t, result.FleetChallenge)
		require.Equal(t, "challenge-123", *result.FleetChallenge)
		require.Equal(t, fleet.CertificateTemplateDelivered, result.Status)
		require.Equal(t, fleet.MDMOperationTypeInstall, result.OperationType)
	})

	t.Run("Returns NotFound for non-existent host", func(t *testing.T) {
		_, err := ds.GetHostCertificateTemplateRecord(ctx, "non-existent-uuid", ct1.ID)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("Returns NotFound for non-existent template", func(t *testing.T) {
		_, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, 99999)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("Returns record even after parent certificate_template is deleted", func(t *testing.T) {
		// Create a new template and record
		ct2, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
			Name:                   "Template2",
			TeamID:                 team1.ID,
			CertificateAuthorityID: ca.ID,
			SubjectName:            "CN=Test Subject 2",
		})
		require.NoError(t, err)

		err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{
			{
				HostUUID:              h1.UUID,
				CertificateTemplateID: ct2.ID,
				FleetChallenge:        ptr.String("challenge-456"),
				Status:                fleet.CertificateTemplateDelivered,
				OperationType:         fleet.MDMOperationTypeInstall,
				Name:                  "Template2",
			},
		})
		require.NoError(t, err)

		// Verify record exists
		result, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct2.ID)
		require.NoError(t, err)
		require.Equal(t, "challenge-456", *result.FleetChallenge)

		// Delete the parent certificate_template
		err = ds.DeleteCertificateTemplate(ctx, ct2.ID)
		require.NoError(t, err)

		// Record should still be accessible
		result, err = ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct2.ID)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, h1.UUID, result.HostUUID)
		require.Equal(t, ct2.ID, result.CertificateTemplateID)
		require.Equal(t, "challenge-456", *result.FleetChallenge)
		require.Equal(t, fleet.CertificateTemplateDelivered, result.Status)
	})
}

func testResendHostCertificateTemplate(t *testing.T, ds *Datastore) {
	defer TruncateTables(t, ds)

	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "Team 1"})
	require.NoError(t, err)

	h1 := test.NewHost(t, ds, "host_1", "127.0.0.1", "1", "1", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID})))
	h1.TeamID = &team1.ID

	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)

	ct1, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "Template1",
		TeamID:                 team1.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Subject 1",
	})
	require.NoError(t, err)

	testCases := []struct {
		name          string
		initialStatus fleet.CertificateTemplateStatus
	}{
		{"from verified", fleet.CertificateTemplateVerified},
		{"from delivered", fleet.CertificateTemplateDelivered},
		{"from failed", fleet.CertificateTemplateFailed},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{
				{
					HostUUID:              h1.UUID,
					CertificateTemplateID: ct1.ID,
					Status:                tc.initialStatus,
					OperationType:         fleet.MDMOperationTypeInstall,
					Name:                  "Template1",
				},
			})
			require.NoError(t, err)

			originalRecord, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct1.ID)
			require.NoError(t, err)
			originalUUID := originalRecord.UUID

			err = ds.ResendHostCertificateTemplate(ctx, h1.ID, ct1.ID)
			require.NoError(t, err)

			updated, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct1.ID)
			require.NoError(t, err)
			require.Equal(t, fleet.CertificateTemplatePending, updated.Status)
			require.NotEqual(t, originalUUID, updated.UUID, "UUID should change after resend")
			require.NotEmpty(t, updated.UUID)

			// Clean up for next subtest
			err = ds.DeleteHostCertificateTemplate(ctx, h1.UUID, ct1.ID)
			require.NoError(t, err)
		})
	}

	t.Run("clears validity fields and deletes challenge", func(t *testing.T) {
		// Insert a delivered record
		err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{
			{
				HostUUID:              h1.UUID,
				CertificateTemplateID: ct1.ID,
				Status:                fleet.CertificateTemplateDelivered,
				OperationType:         fleet.MDMOperationTypeInstall,
				Name:                  "Template1",
			},
		})
		require.NoError(t, err)

		// Create a fleet challenge via the on-demand mechanism
		challenge, err := ds.GetOrCreateFleetChallengeForCertificateTemplate(ctx, h1.UUID, ct1.ID)
		require.NoError(t, err)
		require.NotEmpty(t, challenge)

		// Populate validity fields via UpsertCertificateStatus
		certNotBefore := time.Now().UTC().Truncate(time.Second)
		certNotAfter := certNotBefore.Add(365 * 24 * time.Hour)
		certSerial := "AA:BB:CC:DD:EE"
		certDetail := "enrollment succeeded"
		err = ds.UpsertCertificateStatus(ctx, &fleet.CertificateStatusUpdate{
			HostUUID:              h1.UUID,
			CertificateTemplateID: ct1.ID,
			Status:                fleet.MDMDeliveryVerified,
			NotValidBefore:        &certNotBefore,
			NotValidAfter:         &certNotAfter,
			Serial:                &certSerial,
			Detail:                &certDetail,
			OperationType:         fleet.MDMOperationTypeInstall,
		})
		require.NoError(t, err)

		// Verify fields are populated before resend
		record, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct1.ID)
		require.NoError(t, err)
		require.NotNil(t, record.FleetChallenge)
		require.NotNil(t, record.NotValidBefore)
		require.NotNil(t, record.NotValidAfter)
		require.NotNil(t, record.Serial)
		require.NotNil(t, record.Detail)
		originalUUID := record.UUID

		// Verify challenge exists in challenges table
		var challengeCount int
		err = sqlx.GetContext(ctx, ds.reader(ctx), &challengeCount,
			`SELECT COUNT(*) FROM challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		require.NoError(t, err)
		require.Equal(t, 1, challengeCount)

		// Resend
		err = ds.ResendHostCertificateTemplate(ctx, h1.ID, ct1.ID)
		require.NoError(t, err)

		// Verify all fields are cleared
		updated, err := ds.GetHostCertificateTemplateRecord(ctx, h1.UUID, ct1.ID)
		require.NoError(t, err)
		require.Equal(t, fleet.CertificateTemplatePending, updated.Status)
		require.NotEqual(t, originalUUID, updated.UUID, "UUID should change after resend")
		require.Nil(t, updated.FleetChallenge, "fleet_challenge should be cleared")
		require.Nil(t, updated.NotValidBefore, "not_valid_before should be cleared")
		require.Nil(t, updated.NotValidAfter, "not_valid_after should be cleared")
		require.Nil(t, updated.Serial, "serial should be cleared")
		require.Nil(t, updated.Detail, "detail should be cleared")

		// Verify the challenge row was deleted from the challenges table
		err = sqlx.GetContext(ctx, ds.reader(ctx), &challengeCount,
			`SELECT COUNT(*) FROM challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		require.NoError(t, err)
		require.Equal(t, 0, challengeCount, "challenge should be deleted from challenges table")

		// Clean up
		err = ds.DeleteHostCertificateTemplate(ctx, h1.UUID, ct1.ID)
		require.NoError(t, err)
	})

	t.Run("returns error for non-existent host", func(t *testing.T) {
		err := ds.ResendHostCertificateTemplate(ctx, 99999, ct1.ID)
		require.Error(t, err)
	})

	t.Run("returns error for non-existent template", func(t *testing.T) {
		// Insert a record first so the host exists with some template
		err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{
			{
				HostUUID:              h1.UUID,
				CertificateTemplateID: ct1.ID,
				Status:                fleet.CertificateTemplateVerified,
				OperationType:         fleet.MDMOperationTypeInstall,
				Name:                  "Template1",
			},
		})
		require.NoError(t, err)

		err := ds.ResendHostCertificateTemplate(ctx, h1.ID, 99999)
		require.Error(t, err)
	})
}
