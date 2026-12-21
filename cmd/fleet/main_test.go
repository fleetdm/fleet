package main

import (
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/stretchr/testify/assert"
)

func TestApplyDevFlags_SkipS3Config(t *testing.T) {
	dev_mode.SetOverride("FLEET_DEV_SKIP_S3_CONFIG", "1", t)

	cfg := &config.FleetConfig{}
	applyDevFlags(cfg)

	assert.Empty(t, cfg.S3.CarvesBucket)
	assert.Empty(t, cfg.S3.SoftwareInstallersBucket)
}

func TestApplyDevFlags_DefaultsS3Config(t *testing.T) {
	dev_mode.SetOverride("FLEET_DEV_SKIP_S3_CONFIG", "0", t)

	cfg := &config.FleetConfig{}
	applyDevFlags(cfg)

	assert.Equal(t, "carves-dev", cfg.S3.CarvesBucket)
	assert.Equal(t, "software-installers-dev", cfg.S3.SoftwareInstallersBucket)
}

func TestApplyDevFlags_ServerPrivateKey(t *testing.T) {
	cfg := &config.FleetConfig{}
	applyDevFlags(cfg)
	assert.Equal(t, devServerPrivateKey, cfg.Server.PrivateKey)
	assert.Len(t, cfg.Server.PrivateKey, 32)

	cfg = &config.FleetConfig{Server: config.ServerConfig{PrivateKey: "my-own-dev-key-0123456789abcdef!"}}
	applyDevFlags(cfg)
	assert.Equal(t, "my-own-dev-key-0123456789abcdef!", cfg.Server.PrivateKey)

	cfg = &config.FleetConfig{Server: config.ServerConfig{PrivateKeySecretArn: "test-secret-arn-placeholder"}}
	applyDevFlags(cfg)
	assert.Empty(t, cfg.Server.PrivateKey)
}
