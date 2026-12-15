package mobileconfig

import "github.com/micromdm/plist"

type FDEFileVaultOptionsProfileContent struct {
	PayloadContent []FDEFileVaultOptionsPayload `plist:"PayloadContent"`
}
type FDEFileVaultOptionsPayload struct {
	PayloadType           string `plist:"PayloadType"`
	DestroyFVKeyOnStandby *bool  `plist:"DestroyFVKeyOnStandby"`
	DontAllowFDEEnable    *bool  `plist:"dontAllowFDEEnable"`
}

// ContainsFDEFileVaultOptionsPayload returns true if a com.apple.MCX payload sets DestroyFVKeyOnStandby or
// dontAllowFDEEnable, to any value. dontAllowFDEDisable doesn't count: it can't conflict with Fleet's enforcement.
// https://developer.apple.com/documentation/devicemanagement/fdefilevaultoptions
func ContainsFDEFileVaultOptionsPayload(contents []byte) (bool, error) {
	if len(contents) == 0 {
		return false, nil
	}
	var prof FDEFileVaultOptionsProfileContent
	err := plist.Unmarshal(contents, &prof)
	if err != nil {
		return false, err
	}
	for _, p := range prof.PayloadContent {
		if p.PayloadType == FleetCustomSettingsPayloadType && (p.DestroyFVKeyOnStandby != nil || p.DontAllowFDEEnable != nil) {
			return true, nil
		}
	}
	return false, nil
}

// DiskEncryptionPayloads reports whether the profile is a custom disk encryption profile (FileVault2,
// FDERecoveryKeyEscrow, or FileVault options in com.apple.MCX) and, separately, whether it has an
// FDERecoveryKeyEscrow payload.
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
		diskEncryption, err = ContainsFDEFileVaultOptionsPayload(mc)
	}
	return diskEncryption, escrow, err
}
