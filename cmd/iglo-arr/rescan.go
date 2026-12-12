package main

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/signal"
	"syscall"
	"time"

	"iglo/internal/stacks/arr"
)

func libraryCommand(args []string, command string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	envPath := flags.String("env", "/opt/arr/.env", "stack settings file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	paths := flags.Args()
	validate := arr.ValidateLibraryPaths
	if command == "protect-upscale" {
		validate = arr.ValidateUpscalePaths
	}
	if err := validate(paths); err != nil {
		return err
	}
	env, err := readEnv(*envPath, "SONARR_API_KEY", "RADARR_API_KEY")
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cfg := arr.RescanConfig{Endpoints: arr.DefaultEndpoints, SonarrAPIKey: env["SONARR_API_KEY"], RadarrAPIKey: env["RADARR_API_KEY"]}
	var result any
	switch command {
	case "protect-upscale":
		result, err = arr.ProtectUpscale(ctx, paths, cfg)
	case "shrink-check":
		result, err = arr.ShrinkCheck(ctx, paths, cfg)
	default:
		result, err = arr.Rescan(ctx, paths, cfg)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
func rescan(args []string) error      { return libraryCommand(args, "rescan") }
func shrinkCheck(args []string) error { return libraryCommand(args, "shrink-check") }

func protectUpscale(args []string) error { return libraryCommand(args, "protect-upscale") }
