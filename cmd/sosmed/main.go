package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/ardiandideyashidiq/ikan-kod/internal/bot"
	"github.com/ardiandideyashidiq/ikan-kod/internal/env"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/engine"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/vault"
)

func main() {
	_ = env.Load()

	var (
		resolveOnly   bool
		asJSON        bool
		outDir        string
		lockCookies   bool
		unlockCookies bool
	)

	rootCmd := &cobra.Command{
		Use:          "sosmed [url]",
		Short:        "Fast, lightweight social media downloader & Telegram bot",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := media.SettingsFromEnv()
			if outDir != "" {
				cfg.OutDir = outDir
			}

			if lockCookies {
				pw := os.Getenv("SOSMED_VAULT_PASSWORD")
				if pw == "" {
					return fmt.Errorf("set SOSMED_VAULT_PASSWORD to lock cookies")
				}
				n, err := vault.Lock(cfg.CookieDir, cfg.CookieVault, pw)
				if err != nil {
					return err
				}
				fmt.Printf("Locked %d cookie file(s) into %s\n", n, cfg.CookieVault)
				return nil
			}
			if unlockCookies {
				pw := os.Getenv("SOSMED_VAULT_PASSWORD")
				if pw == "" {
					return fmt.Errorf("set SOSMED_VAULT_PASSWORD to unlock cookies")
				}
				n, err := vault.Unlock(cfg.CookieVault, cfg.CookieDir, pw)
				if err != nil {
					return err
				}
				fmt.Printf("Unlocked %d cookie file(s) into %s\n", n, cfg.CookieDir)
				return nil
			}

			if len(args) == 0 {
				return cmd.Help()
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			eng, err := engine.New(cfg)
			if err != nil {
				return err
			}
			defer eng.Close()

			res, err := eng.Resolve(ctx, args[0])
			if err != nil {
				return err
			}

			if !resolveOnly {
				if err := eng.Download(ctx, res, cfg.OutDir, nil); err != nil {
					return err
				}
			}

			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			fmt.Printf("Platform : %s (%s)\n", res.Platform, res.Resolver)
			if res.Caption != "" {
				fmt.Printf("Caption  : %s\n", res.Caption)
			}
			for i, item := range res.Items {
				if item.LocalPath != "" {
					fmt.Printf("  [%d] %s -> %s (%d bytes)\n", i+1, item.Kind, item.LocalPath, item.SizeBytes)
				} else {
					fmt.Printf("  [%d] %s -> %s\n", i+1, item.Kind, item.URL)
				}
			}
			return nil
		},
	}

	rootCmd.Flags().BoolVar(&resolveOnly, "resolve-only", false, "Resolve media URLs without downloading")
	rootCmd.Flags().BoolVar(&asJSON, "json", false, "Print resolved result as JSON")
	rootCmd.Flags().StringVarP(&outDir, "out", "o", "", "Output directory for downloaded media")
	rootCmd.Flags().BoolVar(&lockCookies, "lock-cookies", false, "Encrypt cookies/ into cookies.enc")
	rootCmd.Flags().BoolVar(&unlockCookies, "unlock-cookies", false, "Decrypt cookies.enc into cookies/")

	botCmd := &cobra.Command{
		Use:   "bot",
		Short: "Run the Telegram bot",
		RunE: func(cmd *cobra.Command, args []string) error {
			botCfg, err := bot.ConfigFromEnv()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			eng, err := engine.New(media.SettingsFromEnv())
			if err != nil {
				return err
			}
			defer eng.Close()

			return bot.Run(ctx, botCfg, eng)
		},
	}
	rootCmd.AddCommand(botCmd)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
