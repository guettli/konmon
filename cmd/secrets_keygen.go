package cmd

import (
	"errors"
	"fmt"
	"os"
	"time"

	"filippo.io/age"
	"github.com/spf13/cobra"
)

var secretsKeygenOut string

var secretsKeygenCmd = &cobra.Command{
	Use:   "secrets-keygen -o FILE",
	Short: "Create a post-quantum age key pair for --secrets-age-recipient",
	Long: `Create a post-quantum age identity (private key) in FILE (mode 0600, not
overwritten) and print its public key (age1pq1...), for
'konmon run --secrets-age-recipient'. The same as 'age-keygen -pq -o FILE'
(age 1.3 or newer); older age versions cannot create such keys.

Keep FILE off the cluster: whoever has it can read every stored version of
the data of the Secrets. Encrypt it with a passphrase if it stays on disk:
  age -p -o FILE.age FILE && shred -u FILE`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if secretsKeygenOut == "" {
			return errors.New("-o FILE is needed: the private key is never printed")
		}
		id, err := age.GenerateHybridIdentity()
		if err != nil {
			return err
		}
		f, err := os.OpenFile(secretsKeygenOut, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		pub := id.Recipient().String()
		_, err = fmt.Fprintf(f, "# created: %s\n# public key: %s\n%s\n", time.Now().Format(time.RFC3339), pub, id)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), pub)
		return err
	},
}

func init() {
	secretsKeygenCmd.Flags().StringVarP(&secretsKeygenOut, "output", "o", "", "File for the private key (created, mode 0600).")
	rootCmd.AddCommand(secretsKeygenCmd)
}
