package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/NerdsWhoFish/ReviewHatch/internal/config"
	"github.com/NerdsWhoFish/ReviewHatch/internal/prompts"
	urfavecli "github.com/urfave/cli/v3"
)

func New(serve func(context.Context, config.Config) error, agentCommands ...*urfavecli.Command) *urfavecli.Command {
	serveAction := func(ctx context.Context, cmd *urfavecli.Command) error {
		if cmd.Args().Len() != 0 {
			return errors.New("serve does not accept positional arguments")
		}
		cfg, err := LoadConfig(cmd)
		if err != nil {
			return err
		}
		return serve(ctx, cfg)
	}
	commands := []*urfavecli.Command{
		{
			Name:   "serve",
			Usage:  "Serve the ReviewHatch Inbox",
			Action: serveAction,
		},
		{
			Name:    "setup",
			Aliases: []string{"init"},
			Usage:   "Create missing operator configuration and editable prompts",
			Action:  setup,
		},
		{
			Name:  "config",
			Usage: "Inspect operator configuration",
			Commands: []*urfavecli.Command{
				{
					Name:   "check",
					Usage:  "Validate the configuration without running tools or opening a listener",
					Action: check,
				},
			},
		},
	}
	return &urfavecli.Command{
		Name:        "reviewhatch",
		Usage:       "Review coding-agent changes in a shared Inbox",
		Description: "Run without arguments to start the local Inbox. Run setup to prepare editable configuration and prompts.",
		Flags: []urfavecli.Flag{
			&urfavecli.StringFlag{Name: "config", Usage: "Path to operator YAML instead of ~/.config/reviewhatch/reviewhatch.yaml"},
		},
		Commands: append(commands, agentCommands...),
		Action:   serveAction,
	}
}

func LoadConfig(command *urfavecli.Command) (config.Config, error) {
	return config.Load(command.Root().String("config"))
}

func setup(_ context.Context, cmd *urfavecli.Command) error {
	if cmd.Args().Len() != 0 {
		return errors.New("setup does not accept positional arguments")
	}
	directory, err := config.Init(cmd.Root().String("config"))
	if err != nil {
		return err
	}
	if err := (prompts.Library{Dir: filepath.Join(directory, "prompts")}).Seed(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.Root().Writer, "ReviewHatch configuration and prompts are ready.")
	return err
}

func check(_ context.Context, cmd *urfavecli.Command) error {
	if cmd.Args().Len() != 0 {
		return errors.New("config check does not accept positional arguments")
	}
	if _, err := LoadConfig(cmd); err != nil {
		return err
	}
	_, err := fmt.Fprintln(cmd.Root().Writer, "ReviewHatch configuration is valid.")
	return err
}
