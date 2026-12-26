package service

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

// These tests cover the gate that decides whether the agent is asked to restore protection.
func TestShouldEnableBitLockerProtection(t *testing.T) {
	protectionOff := fleet.BitLockerProtectionStatusOff
	protectionOn := fleet.BitLockerProtectionStatusOn

	for _, tc := range []struct {
		name          string
		encrypted     *bool
		protection    *int
		bootProtector *bool
		tpmPINSet     bool
		wantNotified  bool
	}{
		{
			name:         "encrypted and protection off is the case this exists for",
			encrypted:    new(true),
			protection:   &protectionOff,
			wantNotified: true,
		},
		{
			name:          "protection on with something able to unseal at boot needs nothing",
			encrypted:     new(true),
			protection:    &protectionOn,
			bootProtector: new(true),
		},
		{
			name:          "protection on with nothing able to unseal at boot still needs repair",
			encrypted:     new(true),
			protection:    &protectionOn,
			bootProtector: new(false),
			wantNotified:  true,
		},
		{
			// An agent that does not report protectors leaves this nil, which must not trigger a repair.
			name:       "protection on and protectors not reported is never acted on",
			encrypted:  new(true),
			protection: &protectionOn,
		},
		{
			// Protectors can be reported while protection status is not.
			name:          "unknown protection status is not acted on even with no boot protector",
			encrypted:     new(true),
			protection:    nil,
			bootProtector: new(false),
		},
		{
			name:       "not encrypted is the encryption flow's job, not this one",
			encrypted:  new(false),
			protection: &protectionOff,
		},
		{
			// An unknown status is not evidence of anything; acting on it is how protectors get destroyed.
			name:       "unknown protection status is never acted on",
			encrypted:  new(true),
			protection: nil,
		},
		{
			name:         "a host that already has a PIN is repaired the same way",
			encrypted:    new(true),
			protection:   &protectionOff,
			tpmPINSet:    true,
			wantNotified: true,
		},
		{
			name:       "host has not reported its disks yet",
			encrypted:  nil,
			protection: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &fleet.Host{
				DiskEncryptionEnabled:     tc.encrypted,
				BitLockerProtectionStatus: tc.protection,
				BitLockerBootProtectorSet: tc.bootProtector,
				TPMPINSet:                 tc.tpmPINSet,
			}
			require.Equal(t, tc.wantNotified, shouldEnableBitLockerProtection(host))
		})
	}
}

func TestSetOrUpdateDiskEncryptionProtection(t *testing.T) {
	// recorder captures what reached the datastore, so each case asserts on values rather than only on invocation.
	type recorder struct {
		storedError   string
		storedOutcome fleet.DiskEncryptionProtectionOutcome
		errorSet      bool
		refetchValue  *bool
	}
	setup := func() (*Service, *mock.Store, *recorder) {
		ds := new(mock.Store)
		svcAuthz, err := authz.NewAuthorizer()
		require.NoError(t, err)
		svc := &Service{ds: ds, authz: svcAuthz}
		rec := &recorder{}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) { return true, nil }
		ds.SetOrUpdateHostBitLockerProtectionOutcomeFunc = func(
			_ context.Context, _ uint, o fleet.DiskEncryptionProtectionOutcome, e string,
		) error {
			rec.errorSet, rec.storedError, rec.storedOutcome = true, e, o
			return nil
		}
		ds.UpdateHostRefetchRequestedFunc = func(_ context.Context, _ uint, value bool) error {
			rec.refetchValue = &value
			return nil
		}
		return svc, ds, rec
	}
	ctx := func() context.Context {
		return host.NewContext(t.Context(), &fleet.Host{ID: 1})
	}

	t.Run("restored clears the reason and asks for a refetch", func(t *testing.T) {
		svc, _, rec := setup()

		require.NoError(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionRestored, ""))
		require.True(t, rec.errorSet)
		require.Empty(t, rec.storedError)
		// osquery owns the protection status, so the status flips on evidence rather than on the agent's assertion.
		require.NotNil(t, rec.refetchValue, "must request a refetch")
		require.True(t, *rec.refetchValue)
	})

	t.Run("failure records the reason for the admin", func(t *testing.T) {
		svc, _, rec := setup()

		require.NoError(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionFailed, "the TPM is not ready"))
		require.Equal(t, "the TPM is not ready", rec.storedError)
		require.Equal(t, fleet.DiskEncryptionProtectionFailed, rec.storedOutcome)
		require.Nil(t, rec.refetchValue, "a host that was not repaired has nothing new to observe")
	})

	t.Run("a deferred repair is recorded as deferred, not failed", func(t *testing.T) {
		svc, _, rec := setup()

		require.NoError(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionDeferred,
			"a restart is pending on this host"))
		require.Equal(t, fleet.DiskEncryptionProtectionDeferred, rec.storedOutcome)
		require.Equal(t, "a restart is pending on this host", rec.storedError)
		require.Nil(t, rec.refetchValue, "nothing has changed on the host yet")
	})

	t.Run("never writes the disk encryption key", func(t *testing.T) {
		for _, outcome := range []fleet.DiskEncryptionProtectionOutcome{
			fleet.DiskEncryptionProtectionRestored,
			fleet.DiskEncryptionProtectionDeferred,
			fleet.DiskEncryptionProtectionFailed,
		} {
			t.Run(string(outcome), func(t *testing.T) {
				svc, ds, _ := setup()
				reason := ""
				if outcome != fleet.DiskEncryptionProtectionRestored {
					reason = "a reason"
				}

				require.NoError(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), outcome, reason))
				require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked, "must not touch the escrowed recovery key")
			})
		}
	})

	t.Run("rejects an unknown outcome", func(t *testing.T) {
		svc, ds, rec := setup()

		err := svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionOutcome("nonsense"), "a reason")
		require.Error(t, err)
		require.False(t, rec.errorSet, "a rejected outcome must not reach the datastore")
		require.Nil(t, rec.refetchValue)
		require.False(t, ds.UpdateHostRefetchRequestedFuncInvoked)
	})

	t.Run("rejects a failure with no reason", func(t *testing.T) {
		for _, outcome := range []fleet.DiskEncryptionProtectionOutcome{
			fleet.DiskEncryptionProtectionFailed,
			fleet.DiskEncryptionProtectionDeferred,
		} {
			t.Run(string(outcome), func(t *testing.T) {
				svc, _, rec := setup()

				require.Error(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), outcome, ""))
				// A blank reason would leave the admin with an "Action required" and nothing to act on.
				require.False(t, rec.errorSet)
			})
		}
	})

	t.Run("whitespace padding never becomes the stored reason", func(t *testing.T) {
		t.Run("padding alone is rejected", func(t *testing.T) {
			svc, _, rec := setup()

			require.Error(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionFailed,
				strings.Repeat(" ", bitLockerProtectionErrorMaxLength+50)))
			require.False(t, rec.errorSet)
		})

		t.Run("padding is stripped so the reason survives truncation", func(t *testing.T) {
			svc, _, rec := setup()

			padded := strings.Repeat(" ", bitLockerProtectionErrorMaxLength+50) + "the TPM is not ready"
			require.NoError(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionFailed, padded))
			require.Equal(t, "the TPM is not ready", rec.storedError)
		})
	})

	t.Run("truncates an over-long reason to a whole number of runes", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			char string
		}{
			{name: "ascii", char: "x"},
			// A rune straddling the cut would be split by a byte-wise slice, and the utf8mb4 write would then fail.
			{name: "multibyte", char: "é"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc, _, rec := setup()

				require.NoError(t, svc.SetOrUpdateDiskEncryptionProtection(ctx(), fleet.DiskEncryptionProtectionFailed,
					strings.Repeat(tc.char, bitLockerProtectionErrorMaxLength+50)))
				require.True(t, utf8.ValidString(rec.storedError))
				// The column is bounded in characters, not bytes.
				require.Equal(t, bitLockerProtectionErrorMaxLength, utf8.RuneCountInString(rec.storedError))
			})
		}
	})
}

// fleetd confirms the key on the disk, but Fleet can't use the one it stored, so it has to store the incoming one.
func TestSetOrUpdateDiskEncryptionKeyReplacesUnusableKey(t *testing.T) {
	const (
		privateKey  = "72414F4A688151F75D032F5CDA095FC4"
		recoveryKey = "111111-222222-333333-444444-555555-666666-000011-000022"
	)
	encrypted, err := mdm.EncryptAndEncode(recoveryKey, privateKey)
	require.NoError(t, err)
	otherEncrypted, err := mdm.EncryptAndEncode(recoveryKey, "5FC472414F4A688151F75D032F5CDA09")
	require.NoError(t, err)
	svcAuthz, err := authz.NewAuthorizer()
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		stored func(ctx context.Context) *fleet.HostDiskEncryptionKey
	}{
		{
			name: "marked as not decryptable, and the replica lags",
			stored: func(ctx context.Context) *fleet.HostDiskEncryptionKey {
				return &fleet.HostDiskEncryptionKey{Base64Encrypted: encrypted, Decryptable: new(!ctxdb.IsPrimaryRequired(ctx))}
			},
		},
		{
			name: "encrypted with another private key",
			stored: func(context.Context) *fleet.HostDiskEncryptionKey {
				return &fleet.HostDiskEncryptionKey{Base64Encrypted: otherEncrypted, Decryptable: new(true)}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc := &Service{
				ds: ds, authz: svcAuthz, logger: slog.New(slog.DiscardHandler),
				config: config.FleetConfig{Server: config.ServerConfig{PrivateKey: privateKey}},
			}
			ds.IsHostConnectedToFleetMDMFunc = func(context.Context, *fleet.Host) (bool, error) { return true, nil }
			ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{MDM: fleet.MDM{WindowsSettings: fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(true)}}}, nil
			}
			ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, _ uint) (*fleet.HostDiskEncryptionKey, error) {
				return tc.stored(ctx), nil
			}
			ds.SetOrUpdateHostDiskEncryptionKeyFunc = func(_ context.Context, _ *fleet.Host, encryptedKey, clientError string, decryptable *bool) (bool, error) {
				decrypted, err := mdm.DecodeAndDecrypt(encryptedKey, privateKey)
				require.NoError(t, err)
				require.Equal(t, recoveryKey, decrypted)
				require.Empty(t, clientError)
				require.Equal(t, new(true), decryptable)
				return false, nil
			}

			ctx := host.NewContext(t.Context(), &fleet.Host{ID: 1, Platform: "windows"})
			require.NoError(t, svc.SetOrUpdateDiskEncryptionKey(ctx, recoveryKey, ""))
			require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
			require.False(t, ds.UpdateHostRefetchRequestedFuncInvoked)
		})
	}
}
