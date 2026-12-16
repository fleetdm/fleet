package mobileconfig

import (
	"github.com/fleetdm/fleet/v4/server/variables"
	"github.com/micromdm/plist"
)

type FDEFileVaultOptionsProfileContent struct {
	PayloadContent []FDEFileVaultOptionsPayload `plist:"PayloadContent"`
}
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
	var prof FDEFileVaultOptionsProfileContent
	if err := plist.Unmarshal(contents, &prof); err != nil {
		return false, false, err
	}
	for _, p := range prof.PayloadContent {
		if p.PayloadType != FleetCustomSettingsPayloadType {
			continue
		}
		destroyFVKey = destroyFVKey || p.DestroyFVKeyOnStandby != nil
		dontAllowFDEEnable = dontAllowFDEEnable || p.DontAllowFDEEnable != nil
	}
	return destroyFVKey, dontAllowFDEEnable, nil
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
