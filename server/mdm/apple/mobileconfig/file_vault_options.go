package mobileconfig

import (
	"fmt"

	"github.com/fleetdm/fleet/v4/server/variables"
	"github.com/micromdm/plist"
)

type FDEFileVaultOptionsPayload struct {
	PayloadType           string `plist:"PayloadType"`
	DestroyFVKeyOnStandby *bool  `plist:"DestroyFVKeyOnStandby"`
	DontAllowFDEEnable    *bool  `plist:"dontAllowFDEEnable"`
}

// ContainsFDEFileVaultOptionsPayload returns true if a com.apple.MCX payload sets DestroyFVKeyOnStandby, to any value.
// This is the set Fleet Free rejects; DiskEncryptionPayloads also counts dontAllowFDEEnable, for the conflict checks.
// https://developer.apple.com/documentation/devicemanagement/fdefilevaultoptions
func ContainsFDEFileVaultOptionsPayload(contents []byte) (bool, error) {
	destroyFVKey, _, err := fileVaultOptions(contents)
	return destroyFVKey, err
}

// fileVaultOptions reports whether a com.apple.MCX payload sets DestroyFVKeyOnStandby or dontAllowFDEEnable, to any
// value. dontAllowFDEDisable never counts: it can't conflict with Fleet's enforcement.
func fileVaultOptions(contents []byte) (destroyFVKey, dontAllowFDEEnable bool, err error) {
	if len(contents) == 0 {
		return false, false, nil
	}
	// Certificate data variables in <data> aren't valid base64 until expanded; remove them as payloadSummary does.
	contents = variables.ProfileDataVariableRegex.ReplaceAll(contents, nil)
	// Payloads decode untyped: other payload types may use these keys with other value types, and only MCX values must
	// be booleans.
	var prof struct {
		PayloadContent []map[string]any `plist:"PayloadContent"`
	}
	if err := plist.Unmarshal(contents, &prof); err != nil {
		return false, false, err
	}
	for _, p := range prof.PayloadContent {
		if p["PayloadType"] != FleetCustomSettingsPayloadType {
			continue
		}
		hasDestroy, err := mcxBoolOption(p, "DestroyFVKeyOnStandby")
		if err != nil {
			return false, false, err
		}
		hasDontAllow, err := mcxBoolOption(p, "dontAllowFDEEnable")
		if err != nil {
			return false, false, err
		}
		destroyFVKey = destroyFVKey || hasDestroy
		dontAllowFDEEnable = dontAllowFDEEnable || hasDontAllow
	}
	return destroyFVKey, dontAllowFDEEnable, nil
}

// mcxBoolOption reports whether an MCX payload sets key, which must then be a boolean.
func mcxBoolOption(payload map[string]any, key string) (bool, error) {
	v, ok := payload[key]
	if !ok {
		return false, nil
	}
	if _, ok := v.(bool); !ok {
		return false, fmt.Errorf("%s payload: %s must be a boolean", FleetCustomSettingsPayloadType, key)
	}
	return true, nil
}

// DiskEncryptionPayloads classifies the profile for the disk encryption conflict checks. diskEncryption is true for
// FileVault2, FDERecoveryKeyEscrow, or a com.apple.MCX payload setting DestroyFVKeyOnStandby or dontAllowFDEEnable;
// escrow is true for FDERecoveryKeyEscrow. This is wider than what Fleet Free rejects (see ScreenPayloads), which still
// accepts dontAllowFDEEnable.
func (mc Mobileconfig) DiskEncryptionPayloads() (diskEncryption, escrow bool, err error) {
	summaries, err := mc.payloadSummary()
	if err != nil {
		return false, false, err
	}
	var mcx bool
	for _, s := range summaries {
		switch s.Type {
		case FleetRecoveryKeyEscrowPayloadType:
			diskEncryption, escrow = true, true
		case FleetFileVaultPayloadType:
			diskEncryption = true
		case FleetCustomSettingsPayloadType:
			mcx = true
		}
	}
	if !diskEncryption && mcx {
		destroyFVKey, dontAllowFDEEnable, err := fileVaultOptions(mc)
		return destroyFVKey || dontAllowFDEEnable, escrow, err
	}
	return diskEncryption, escrow, nil
}
