package main

import (
	"github.com/arcentrix/arcentra/internal/control/repo"
	"github.com/arcentrix/arcentra/pkg/database"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func init() {
	var configPath string
	command := &cobra.Command{Use: "agent-signing-key", Short: "Generate a random Agent signing key (AGENT_SECRET_KEY) when none is configured", RunE: func(cmd *cobra.Command, _ []string) error {
		cfg := viper.New()
		cfg.SetConfigFile(configPath)
		if err := cfg.ReadInConfig(); err != nil {
			return err
		}
		var settings database.Database
		if err := cfg.UnmarshalKey("database", &settings); err != nil {
			return err
		}
		manager, err := database.NewManager(settings)
		if err != nil {
			return err
		}
		defer manager.Close()
		created, err := repo.EnsureAgentSigningKey(cmd.Context(), manager.Default())
		if err != nil {
			return err
		}
		if created {
			cmd.Println("Agent signing key generated. Restart every control-plane instance before enrolling Agents.")
		} else {
			cmd.Println("Agent signing key already configured; left unchanged. Use PUT /api/v1/settings/AGENT_SECRET_KEY to rotate it.")
		}
		return nil
	}}
	command.Flags().StringVar(&configPath, "conf", "conf.d/config.toml", "Private configuration file for target database")
	rootCmd.AddCommand(command)
}
