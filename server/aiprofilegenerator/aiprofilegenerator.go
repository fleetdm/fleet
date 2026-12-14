// Package aiprofilegenerator generates with the customer's AI provider through pkg/profilegenerator.  The Fleet server
// wires it in at startup.  It's its own package so that fleetctl, which imports the server's service package, doesn't
// carry the generator's schemas.
package aiprofilegenerator

import (
	"context"
	"log/slog"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// New returns a fleet.NewAIProfileGeneratorFunc that makes its provider clients with newClient, which is llm.New
// outside tests.
func New(newClient func(llm.Provider, string) (llm.Client, error), logger *slog.Logger) fleet.NewAIProfileGeneratorFunc {
	return func(settings fleet.AIProviderSettings, apiKey string) (fleet.AIProfileGenerator, error) {
		client, err := newClient(llm.Provider(settings.Provider), apiKey)
		if err != nil {
			return nil, err
		}
		models := profilegenerator.BYOModels(settings.Models.Low, settings.Models.High)
		return &generator{generator: profilegenerator.New(client, models, logger)}, nil
	}
}

type generator struct {
	generator *profilegenerator.Generator
}

func (g *generator) GenerateProfile(ctx context.Context, platform, instructions string) (*fleet.AIGeneratedProfile, error) {
	result, err := g.generator.Generate(ctx, profilegenerator.Platform(platform), instructions)
	switch {
	case err != nil:
		return nil, err
	case result.ContentDidNotMatchProfileType:
		return nil, fleet.ErrAIGenerationUnusable
	case result.Refused, result.Profile == nil:
		return nil, &fleet.AIGenerationDeclinedError{Reason: result.Reason}
	}
	return &fleet.AIGeneratedProfile{
		ProfileType:        string(result.ProfileType),
		Profile:            result.Profile.Profile,
		DeliveryNotes:      result.Profile.DeliveryNotes,
		AdditionalProfiles: len(result.Profile.AdditionalProfiles),
	}, nil
}

func (g *generator) NameAndDescribeProfile(ctx context.Context, platform, instructions string) (string, string, error) {
	named, err := g.generator.NameAndDescribe(ctx, profilegenerator.Platform(platform), instructions)
	switch {
	case err != nil:
		return "", "", err
	case named.Declined:
		return "", "", &fleet.AIGenerationDeclinedError{}
	}
	return named.Name, named.Description, nil
}

func (g *generator) InterpretPolicy(ctx context.Context, sql string) (string, string, error) {
	interpretation, err := g.generator.InterpretPolicy(ctx, sql)
	if err != nil {
		return "", "", err
	}
	return interpretation.Risks, interpretation.WhatWillProbablyHappenDuringMaintenance, nil
}
