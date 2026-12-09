package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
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
		logPth string
	)
	cmd := &cobra.Command{
		Use:   "scout <file>",
		Short: "council review for a markdown file (never edits artifacts)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := runScoutReview(format, output, logPth, args[0]); err != nil {
				// The design contract: a council that could not run — config
				// incomplete, artifact unreadable, engine failure — is never
				// a generic cobra error (exit 1). It fails closed with the
				// documented execution-or-configuration exit code 4.
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Error:", err)
				os.Exit(4)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&format, "format", "f", "text", "output format: text|json")
	cmd.Flags().StringVarP(&output, "output", "o", "", "write the JSON report to a file")
	cmd.Flags().StringVar(&logPth, "log", "", "write a raw JSON-lines run log to this path (- = stderr)")
	cmd.AddCommand(scoutConfigCmd())
	return cmd
}

// runScoutReview is the scout review pipeline: resolve the store, load the
// wiring, run the council, emit the report. Every error returned from here
// maps to the execution-or-configuration exit code 4.
func runScoutReview(format, output, logPath, artifact string) error {
	store, err := findStore()
	if err != nil {
		return err
	}
	cfg, err := scout.LoadConfig(store)
	if err != nil {
		return err
	}
	// The run log is opt-in (design §Output: Run log): "-" tails it on
	// stderr, a path writes a JSON-lines file. A log carries the sanitized
	// artifact and raw answers, so it is the caller's file to keep out of
	// git.
	var runLog io.Writer
	switch logPath {
	case "":
	case "-":
		runLog = os.Stderr
	default:
		f, ferr := os.Create(logPath)
		if ferr != nil {
			return fmt.Errorf("open run log: %w", ferr)
		}
		defer func() { _ = f.Close() }()
		runLog = f
	}
	rep, proposals, err := scout.Review(context.Background(), cfg, scout.ReviewOptions{
		ArtifactPath: artifact,
		StoreDir:     store,
		RunLog:       runLog,
	})
	if err != nil {
		return err
	}
	return emitScout(rep, proposals.List(), format, output)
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
				for seat, refs := range cfg.SeatModels {
					parts := make([]string, 0, len(refs))
					for _, r := range refs {
						parts = append(parts, r.String())
					}
					fmt.Printf("seat %s: %s\n", seat, strings.Join(parts, ", "))
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "remove <name>",
			Short: "remove a provider and any seat or judge models referencing it",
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
				for seat, refs := range cfg.SeatModels {
					kept := scout.ModelRefList{}
					for _, r := range refs {
						if r.Provider != args[0] {
							kept = append(kept, r)
						}
					}
					if len(kept) == 0 {
						delete(cfg.SeatModels, seat)
					} else {
						cfg.SeatModels[seat] = kept
					}
				}
				// The judge is not a seat: a judge_model referencing the
				// removed provider would fail Validate on every future
				// review with exit 4 until hand-edited.
				if cfg.JudgeModel.Provider == args[0] {
					cfg.JudgeModel = scout.ModelRef{}
				}
				if err := cfg.Validate(); err != nil {
					return err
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
			Short: "replace a seat's staffing with one model (or the judge with 'judge')",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				target, refStr := args[0], args[1]
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				ref, err := parseModelRef(cfg, refStr)
				if err != nil {
					return err
				}
				prov, err := cfg.Provider(ref.Provider)
				if err != nil {
					return fmt.Errorf("%w (add it first with: vanguard scout config provider add)", err)
				}
				if len(prov.Models) != 0 && !slices.Contains(prov.Models, ref.Model) {
					return fmt.Errorf("model %q is not listed on provider %q (configured: %s)",
						ref.Model, ref.Provider, strings.Join(prov.Models, ", "))
				}
				if target == string(scout.SeatJudge) {
					// judge_model wins in JudgeRef(), so assigning the judge
					// through the CLI must update it, not only the fallback.
					cfg.JudgeModel = ref
					if cfg.SeatModels != nil {
						delete(cfg.SeatModels, string(scout.SeatJudge))
					}
				} else if err := cfg.SetSeatModel(target, ref); err != nil {
					return err
				}
				fmt.Printf("seat %s: %s\n", target, ref.String())
				return cfg.SaveUser()
			},
		},
		&cobra.Command{
			Use:   "add <seat> <provider/model>",
			Short: "append one model to a seat's staffing (same-seat models must differ)",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				target, refStr := args[0], args[1]
				store, err := findStore()
				if err != nil {
					return err
				}
				cfg, err := scout.LoadConfig(store)
				if err != nil {
					return err
				}
				ref, err := parseModelRef(cfg, refStr)
				if err != nil {
					return err
				}
				prov, err := cfg.Provider(ref.Provider)
				if err != nil {
					return fmt.Errorf("%w (add it first with: vanguard scout config provider add)", err)
				}
				if len(prov.Models) != 0 && !slices.Contains(prov.Models, ref.Model) {
					return fmt.Errorf("model %q is not listed on provider %q (configured: %s)",
						ref.Model, ref.Provider, strings.Join(prov.Models, ", "))
				}
				if err := cfg.AddSeatModel(target, ref); err != nil {
					return err
				}
				refs, _ := cfg.RefsFor(scout.SeatName(target))
				shown := make([]string, 0, len(refs))
				for _, r := range refs {
					shown = append(shown, r.String())
				}
				fmt.Printf("seat %s: [%s]\n", target, strings.Join(shown, ", "))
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
				if args[0] == string(scout.SeatJudge) {
					cfg.JudgeModel = scout.ModelRef{}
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

// parseModelRef splits "<provider>/<model>" at the slash separating a
// configured provider name from the model id. Model ids may themselves
// contain slashes (e.g. "netmind/MiniMax/MiniMax-M3"), so the provider name
// is matched against the configured providers first, longest name first;
// the plain first-slash split stays as the fallback for providers that are
// not configured yet (the caller then reports the unknown provider).
func parseModelRef(cfg *scout.Config, refStr string) (scout.ModelRef, error) {
	names := make([]string, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		names = append(names, p.Name)
	}
	sort.Slice(names, func(i, j int) bool { return len(names[j]) < len(names[i]) })
	for _, name := range names {
		prefix := name + "/"
		if strings.HasPrefix(refStr, prefix) && len(prefix) < len(refStr) {
			return scout.ModelRef{Provider: name, Model: refStr[len(prefix):]}, nil
		}
	}
	parts := strings.SplitN(refStr, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return scout.ModelRef{}, fmt.Errorf("model ref must be provider/model, got %q", refStr)
	}
	return scout.ModelRef{Provider: parts[0], Model: parts[1]}, nil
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
// swallows the exit code: CI reads the process status, not just the file —
// and a failed save must not mask the verdict either, so the contract code
// wins and the save failure rides the report's error list plus stderr.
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
	var saveErr error
	if output != "" {
		saveErr = os.WriteFile(output, saved, 0o644)
	}
	code, err := scoutExitDecision(rep, saveErr)
	if code != 0 {
		os.Exit(code)
	}
	return err
}

// scoutExitDecision decides the process exit for a finished review whose
// report save may also have failed. The review's own contract wins: an
// execution failure (4) or an open MAJOR cluster (3) must surface even when
// -o could not be written (bug sweep: the WriteFile error returned first,
// so every failed save exited 4 and CI lost the MAJOR verdict). A clean
// review keeps the pre-existing behavior: the failed save is the run's
// error and the caller exits 4.
func scoutExitDecision(rep *scout.RunReport, saveErr error) (int, error) {
	code := scout.ExitCode(rep)
	if code == 0 {
		return 0, saveErr
	}
	if saveErr != nil {
		note := fmt.Sprintf("saving the report failed: %v", saveErr)
		rep.Errors = append(rep.Errors, note)
		_, _ = fmt.Fprintln(os.Stderr, "Warning:", note)
	}
	return code, nil
}
