package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bacanoo-io/norca-mock-apm/pkg/instance"
	"github.com/bacanoo-io/norca-mock-apm/pkg/server"
	"github.com/spf13/cobra"
)

var restartDaemonMode bool

var restartCmd = &cobra.Command{
	Use:   "restart",
	Short: "Restart the mock APM server",
	Long: `Stop the running instance, if any, and start a new one.

The new instance takes its ports and listener settings (TLS, mTLS, required
headers) from this command's flags; it does not inherit them from the stopped
instance.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		absDir, err := filepath.Abs(dataDir)
		if err != nil {
			return fmt.Errorf("invalid data dir: %w", err)
		}

		// Validate the new listener settings before the running instance
		// is stopped, so a bad flag leaves it serving.
		grpcCfg, err := listenerOpts.grpcConfig()
		if err != nil {
			return err
		}

		inst, err := instance.Read(absDir)
		if err == nil && inst != nil {
			fmt.Printf("Stopping existing NORCA Mock APM instance (PID: %d)...\n", inst.PID)
			callCtx, callCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = server.CallShutdown(callCtx, inst.AdminPort)
			callCancel()

			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if !instance.IsProcessAlive(inst.PID) {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}

			if instance.IsProcessAlive(inst.PID) {
				if proc, err := os.FindProcess(inst.PID); err == nil {
					_ = proc.Kill()
				}
			}
			_ = instance.Remove(absDir)
			time.Sleep(500 * time.Millisecond) // Allow ports to be fully released
		}

		fmt.Println("Starting NORCA Mock APM...")
		if restartDaemonMode {
			return runDaemon(absDir, grpcCfg)
		}
		return runForeground(absDir, grpcCfg)
	},
}

func init() {
	restartCmd.Flags().BoolVarP(&restartDaemonMode, "daemon", "b", true, "Run restarted server in the background (daemon mode)")
	addListenerFlags(restartCmd)
	rootCmd.AddCommand(restartCmd)
}
