package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vanguard-lint/vanguard/internal/scout"
)

// scoutCmd is the council reviewer: one command evaluates a markdown file;
// `scout config` manages wiring and policy. Exit codes follow the design
// contract: 0 clean, 3 open MAJOR, 4 execution or config error.
func scoutCmd() *cobra.Command {
	var (
		format string
		output string
	)
	cmd := &cobra.Command{
		Use:   "scout <file>",
		Short: "council review for a markdown file (never edits artifacts)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := findStore()
			if err != nil {
				return err
			}
			cfg, err := scout.LoadConfig(store)
			if err != nil {
				return err
			}
			rep, proposals, err := scout.Review(context.Background(), cfg, scout.ReviewOptions{
				ArtifactPath: args[0],
				StoreDir:     store,
			})
			if err != nil {
				return err
			}
			return emitScout(rep, proposals.List(), format, output)
		},
	}
	cmd.Flags().StringVarP(&format, "format", "f", "text", "output format: text|json")
	cmd.Flags().StringVarP(&output, "output", "o", "", "write the JSON report to a file")
	cmd.AddCommand(scoutConfigCmd())
	return cmd
}

func scoutConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "manage scout config: wiring in ~/.vanguard/scout.yaml, policy in the store",
	}
	cmd.AddCommand(scoutProviderCmd(), scoutModelCmd(), &cobra.Command{
		Use:   "migrate",
		Short: "move LLM wiring from the store scout.yaml to ~/.vanguard/scout.yaml (one-time split)",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := findStore()
			if err != nil {
				return err
			}
			summary, err := scout.MigrateWiring(store)
			if err != nil {
				return err
			}
			fmt.Println(summary)
			return nil
		},
	})
	return cmd
}

func scoutProviderCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "provider",
		Short: "add, list, or remove LLM providers (API keys stay in env vars)",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "add <name>",
			Short: "add a provider: --base-url, --api-key-env, --model (repeatable)",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				baseURL, _ := cmd.Flags().GetString("base-url")
				keyEnv, _ := cmd.Flags().GetString("api-key-env")
				models, _ := cmd.Flags().GetStringArray("model")
				if baseURL == "" || keyEnv == "" || len(models) == 0 {
					return fmt.Errorf("--base-url, --api-key-env, and at least one --model are required")
				}
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				if _, err := cfg.Provider(args[0]); err == nil {
					return fmt.Errorf("provider %q already exists — remove it first", args[0])
				}
				cfg.Providers = append(cfg.Providers, scout.ProviderConfig{
					Name: args[0], Kind: "openai-compat", BaseURL: baseURL, APIKeyEnv: keyEnv, Models: models,
				})
				if cfg.WorkspaceRoot == "" {
					cfg.WorkspaceRoot = repoRootOf(store)
				}
				if err := cfg.Validate(); err != nil {
					return err
				}
				if err := cfg.SaveUser(); err != nil {
					return err
				}
				fmt.Printf("provider %q saved to the user config (~/.vanguard/scout.yaml, never committed; key read from $%s at call time)\n", args[0], keyEnv)
				return nil
			},
		},
		&cobra.Command{
			Use:   "list",
			Short: "list configured providers and seat models",
			RunE: func(cmd *cobra.Command, args []string) error {
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				if len(cfg.Providers) == 0 {
					fmt.Println("no providers configured")
					fmt.Println("start: vanguard scout config provider add <name> --base-url https://... --api-key-env MY_KEY --model <model>")
					return nil
				}
				for _, p := range cfg.Providers {
					fmt.Printf("%s  kind=%s base_url=%s api_key_env=$%s models=%s\n",
						p.Name, p.Kind, p.BaseURL, p.APIKeyEnv, strings.Join(p.Models, ","))
				}
				for seat, m := range cfg.SeatModels {
					fmt.Printf("seat %s: %s\n", seat, m.String())
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "remove <name>",
			Short: "remove a provider and any seat models referencing it",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				if _, err := cfg.Provider(args[0]); err != nil {
					return err
				}
				var kept []scout.ProviderConfig
				for _, p := range cfg.Providers {
					if p.Name != args[0] {
						kept = append(kept, p)
					}
				}
				cfg.Providers = kept
				for seat, m := range cfg.SeatModels {
					if m.Provider == args[0] {
						delete(cfg.SeatModels, seat)
					}
				}
				if err := cfg.SaveUser(); err != nil {
					return err
				}
				fmt.Printf("provider %q removed\n", args[0])
				return nil
			},
		},
	)
	cmd.PersistentFlags().String("base-url", "", "OpenAI-compatible endpoint base URL")
	cmd.PersistentFlags().String("api-key-env", "", "name of the env var holding the API key")
	cmd.PersistentFlags().StringArray("model", nil, "model name (repeatable)")
	return cmd
}

func scoutModelCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "model",
		Short: "assign models to seats and the judge",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "set <seat> <provider/model>",
			Short: "assign a model to a seat (or the judge with 'judge')",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				target, refStr := args[0], args[1]
				parts := strings.SplitN(refStr, "/", 2)
				if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
					return fmt.Errorf("model ref must be provider/model, got %q", refStr)
				}
				ref := scout.ModelRef{Provider: parts[0], Model: parts[1]}
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				if _, err := cfg.Provider(ref.Provider); err != nil {
					return fmt.Errorf("%w (add it first with: vanguard scout config provider add)", err)
				}
				if err := cfg.SetSeatModel(target, ref); err != nil {
					return err
				}
				fmt.Printf("seat %s: %s\n", target, ref.String())
				return cfg.SaveUser()
			},
		},
		&cobra.Command{
			Use:   "clear <seat>",
			Short: "clear a seat assignment",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				if cfg.SeatModels != nil {
					delete(cfg.SeatModels, args[0])
				}
				return cfg.SaveUser()
			},
		},
	)
	return cmd
}

// repoRootOf returns the parent of the .vanguard directory.
func repoRootOf(store string) string {
	return parentDir(store)
}

func parentDir(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i <= 0 {
		return p
	}
	return p[:i]
}

// emitScout prints and optionally saves the review output, then exits with
// the design contract code (3 when open MAJOR clusters exist). Saving never
// swallows the exit code: CI reads the process status, not just the file.
func emitScout(rep *scout.RunReport, proposals []scout.FixProposal, format, output string) error {
	var saved []byte
	switch format {
	case "json":
		s, err := scout.RenderJSON(rep, proposals)
		if err != nil {
			return err
		}
		fmt.Println(s)
		saved = []byte(s + "\n")
	case "text":
		fmt.Print(scout.RenderText(rep, proposals))
		if output != "" {
			s, err := scout.RenderJSON(rep, proposals)
			if err != nil {
				return err
			}
			saved = []byte(s + "\n")
		}
	default:
		return fmt.Errorf("unknown format %q (use text or json)", format)
	}
	if output != "" {
		if err := os.WriteFile(output, saved, 0o644); err != nil {
			return err
		}
	}
	if code := scout.ExitCode(rep); code != 0 {
		os.Exit(code)
	}
	return nil
}
