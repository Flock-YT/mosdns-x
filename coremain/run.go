/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package coremain

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/go-viper/mapstructure/v2"
	"github.com/kardianos/service"
	"github.com/pmkol/mosdns-x/pkg/config_expand"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/mlog"
)

type serverFlags struct {
	c         string
	dir       string
	cpu       int
	asService bool
}

var rootCmd = &cobra.Command{
	Use: "mosdns",
}

func init() {
	sf := new(serverFlags)
	startCmd := &cobra.Command{
		Use:   "start [-c config_file] [-d working_dir]",
		Short: "Start mosdns main program.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if sf.asService {
				svc, err := service.New(&serverService{f: sf}, svcCfg)
				if err != nil {
					return fmt.Errorf("failed to init service, %w", err)
				}
				return svc.Run()
			}
			return StartServer(sf)
		},
		DisableFlagsInUseLine: true,
		SilenceUsage:          true,
	}
	rootCmd.AddCommand(startCmd)
	fs := startCmd.Flags()
	fs.StringVarP(&sf.c, "config", "c", "", "config file")
	fs.StringVarP(&sf.dir, "dir", "d", "", "working dir")
	fs.IntVar(&sf.cpu, "cpu", 0, "set runtime.GOMAXPROCS")
	fs.BoolVar(&sf.asService, "as-service", false, "start as a service")
	fs.MarkHidden("as-service")

	serviceCmd := &cobra.Command{
		Use:   "service",
		Short: "Manage mosdns as a system service.",
	}
	serviceCmd.PersistentPreRunE = initService
	serviceCmd.AddCommand(
		newSvcInstallCmd(),
		newSvcUninstallCmd(),
		newSvcStartCmd(),
		newSvcStopCmd(),
		newSvcRestartCmd(),
		newSvcStatusCmd(),
	)
	rootCmd.AddCommand(serviceCmd)
}

func AddSubCmd(c *cobra.Command) {
	rootCmd.AddCommand(c)
}

func Run() error {
	return rootCmd.Execute()
}

func StartServer(sf *serverFlags) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return startServer(ctx, sf)
}
func startServer(ctx context.Context, sf *serverFlags) error {
	if sf.cpu > 0 {
		runtime.GOMAXPROCS(sf.cpu)
	}

	if len(sf.dir) > 0 {
		err := os.Chdir(sf.dir)
		if err != nil {
			return fmt.Errorf("failed to change the current working directory, %w", err)
		}
		mlog.L().Info("working directory changed", zap.String("path", sf.dir))
	}

	cfg, fileUsed, err := loadConfig(sf.c)
	if err != nil {
		return fmt.Errorf("fail to load config, %w", err)
	}

	if err := mergeInclude(cfg, 0, []string{fileUsed}); err != nil {
		return fmt.Errorf("failed to load sub config file, %w", err)
	}

	if err := runMosdns(ctx, cfg); err != nil {
		return fmt.Errorf("mosdns exited, %w", err)
	}
	return nil
}

// loadConfig load a config from a file. If filePath is empty, it will
// automatically search and load a file which name start with "config".
func loadConfig(filePath string) (*Config, string, error) {
	return loadConfigFile(filePath, false)
}

func loadConfigFile(filePath string, included bool) (*Config, string, error) {
	v := viper.New()

	if len(filePath) > 0 {
		v.SetConfigFile(filePath)
	} else {
		v.SetConfigName("config")
		v.AddConfigPath(".")
	}

	if err := v.ReadInConfig(); err != nil {
		return nil, "", fmt.Errorf("failed to read config: %w", err)
	}

	if included && (v.InConfig("state_dir") || v.InConfig("mode") || v.InConfig("doh_token_auth")) {
		return nil, "", fmt.Errorf("state_dir, mode and doh_token_auth must be set in the main file")
	}
	// Reject non-string credentials before weak decoding can alter a password
	// (e.g. YAML numbers) or include a secret in a type conversion error.
	keys := v.AllKeys()
	for _, key := range []string{"console.username", "console.password", "console.password_hash"} {
		if v.InConfig(key) || slices.Contains(keys, key) {
			if value, ok := v.Get(key).(string); !ok || value == "" {
				return nil, "", fmt.Errorf("%s must be a non-empty string", key)
			}
		}
	}
	// Weak decoding could turn a string or number into a plaintext opt-in.
	// Check explicit nulls too, before AllSettings drops them.
	for _, key := range []string{"console.allow_insecure_http", "doh_token_auth"} {
		if !v.InConfig(key) && !slices.Contains(keys, key) {
			continue
		}
		if _, ok := v.Get(key).(bool); !ok {
			return nil, "", fmt.Errorf("%s must be a boolean", key)
		}
	}
	for _, key := range []string{"mode", "state_dir", "console.cert", "console.key"} {
		if v.InConfig(key) || slices.Contains(keys, key) {
			if value, ok := v.Get(key).(string); !ok || strings.TrimSpace(value) == "" {
				return nil, "", fmt.Errorf("%s must be a non-empty string", key)
			}
		}
	}
	if err := checkProxyInput(v); err != nil {
		return nil, "", err
	}
	settings, err := config_expand.ExpandConfig(v.AllSettings())
	if err != nil {
		return nil, "", fmt.Errorf("failed to expand config parameters: %w", err)
	}
	expanded := viper.New()
	if err := expanded.MergeConfigMap(settings); err != nil {
		return nil, "", fmt.Errorf("failed to prepare expanded config: %w", err)
	}
	decoderOpt := func(cfg *mapstructure.DecoderConfig) {
		cfg.ErrorUnused = true
		cfg.TagName = "yaml"
		cfg.WeaklyTypedInput = true
	}

	cfg := new(Config)
	if err := expanded.Unmarshal(cfg, decoderOpt); err != nil {
		return nil, "", fmt.Errorf("failed to unmarshal config: %w", err)
	}
	// AllSettings drops nulls and empty maps. InConfig sees empty maps but
	// only AllKeys distinguishes an explicit null from an omitted section.
	if cfg.Console == nil && (v.InConfig("console") || slices.Contains(keys, "console")) {
		return nil, "", fmt.Errorf("console must contain administrator settings")
	}
	if cfg.StateDir == "" {
		cfg.StateDir = "runtime-data"
	}
	if !filepath.IsAbs(cfg.StateDir) {
		cfg.StateDir = filepath.Join(filepath.Dir(v.ConfigFileUsed()), cfg.StateDir)
	}
	if !included && sameLocation(v.ConfigFileUsed(), filepath.Join(cfg.StateDir, "settings.yaml")) {
		return nil, "", fmt.Errorf("the main configuration and state_dir/settings.yaml must be separate files")
	}
	if c := cfg.Console; c != nil && !filepath.IsAbs(c.DataDir) {
		if c.DataDir == "" {
			c.DataDir = "console-data"
		}
		c.DataDir = filepath.Join(filepath.Dir(v.ConfigFileUsed()), c.DataDir)
	}
	return cfg, v.ConfigFileUsed(), nil
}

// Resolve lexical aliases even before creation, and filesystem aliases for
// existing files and directories. The panel must never edit the main config.
func sameLocation(a, b string) bool {
	x, errA := filepath.Abs(a)
	y, errB := filepath.Abs(b)
	if errA == nil && errB == nil && x == y {
		return true
	}
	f, errA := os.Stat(a)
	g, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(f, g)
}

func mergeInclude(cfg *Config, depth int, paths []string) error {
	depth++
	if depth > 8 {
		return fmt.Errorf("maximun include depth reached, include path is %s", strings.Join(paths, " -> "))
	}

	includedCfg := new(Config)
	for _, subCfgFile := range cfg.Include {
		if cfg.StateDir != "" && sameLocation(subCfgFile, filepath.Join(cfg.StateDir, "settings.yaml")) {
			return fmt.Errorf("state_dir/settings.yaml cannot be included as a main configuration fragment")
		}
		subPaths := append(paths, subCfgFile)
		mlog.L().Info("reading sub config", zap.String("file", subCfgFile))
		subCfg, _, err := loadConfigFile(subCfgFile, true)
		if err != nil {
			return fmt.Errorf("failed to load sub config, %w", err)
		}
		if subCfg.Console != nil {
			return fmt.Errorf("console must be configured in the main file, not include %q", subCfgFile)
		}
		// Nested includes still belong to the main file's runtime directory.
		subCfg.StateDir = cfg.StateDir
		if err := mergeInclude(subCfg, depth, subPaths); err != nil {
			return err
		}

		includedCfg.DataProviders = append(includedCfg.DataProviders, subCfg.DataProviders...)
		includedCfg.Plugins = append(includedCfg.Plugins, subCfg.Plugins...)
		includedCfg.Servers = append(includedCfg.Servers, subCfg.Servers...)
	}

	cfg.DataProviders = append(includedCfg.DataProviders, cfg.DataProviders...)
	cfg.Plugins = append(includedCfg.Plugins, cfg.Plugins...)
	cfg.Servers = append(includedCfg.Servers, cfg.Servers...)
	return nil
}
