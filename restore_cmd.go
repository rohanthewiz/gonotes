package main

import (
	"fmt"
	"gonotes/models"
	"os"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
	"github.com/urfave/cli/v2"
)

// restoreCommand is `gonotes restore [set]`: put a backup set back in place of
// the live databases, with the server stopped. It used to be a documented
// file copy (N-085), which a sync spoke cannot survive unaided: see
// models/backup_restore.go for why it also renews the spoke's sync identity.
//
//	gonotes restore            the newest set
//	gonotes restore <name>     a set in the backup directory (`gonotes backup list`)
//	gonotes restore <path>     a set's directory anywhere
//
// The databases it replaces are moved to data/pre-restore-<stamp>/, never
// deleted, so restoring the wrong set is undone by moving them back.
func restoreCommand(defaultDir string) *cli.Command {
	return &cli.Command{
		Name:      "restore",
		Usage:     "Replace the note databases with a backup (server stopped)",
		ArgsUsage: "[latest | <set name> | <set directory>]",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "dir",
				Aliases: []string{"d"},
				Value:   defaultDir,
				Usage:   "working directory for data and config",
			},
			&cli.StringFlag{
				Name:    "out",
				Aliases: []string{"o"},
				Usage:   "backup directory to look in (default: $" + models.BackupDirEnv + ", else <dir>/data/backups)",
			},
			&cli.BoolFlag{
				Name:  "yes",
				Usage: "do not ask for confirmation",
			},
		},
		Action: func(c *cli.Context) error {
			return runRestore(c.String("dir"), c.String("out"), c.Args().First(), c.Bool("yes"))
		},
	}
}

func runRestore(dir, out, which string, yes bool) error {
	invokedFrom, _ := os.Getwd()
	if err := enterDataDir(dir); err != nil {
		return err
	}
	cfg := backupConfigFor(out, 0, invokedFrom)

	if url, busy := serverHoldingDataDir(models.ResolvedDataDir()); busy {
		return fmt.Errorf("a GoNotes server at %s has these notes open; stop it, then restore", url)
	}

	logger.SetLogLevel("error")
	// Open and close once to learn whether another process holds the files.
	// Any other failure to open is no reason to refuse: damaged databases are
	// one of the reasons to restore.
	if err := models.InitDB(); err != nil {
		models.CloseDB()
		if models.IsDBLocked(err) {
			return serr.Wrap(err, "another GoNotes process has these notes open; stop it, then restore")
		}
	} else {
		models.CloseDB()
	}

	plan, err := models.FindBackupSet(cfg.Dir, which)
	if err != nil {
		return err
	}
	fmt.Printf("Restore the backup taken %s (%s, %s)\nover the notes in %s?\n",
		plan.Set.TakenAt.Local().Format("2006-01-02 15:04"), plan.Set.Name, humanBytes(plan.Set.TotalBytes()), plan.DataDir)
	fmt.Println("The current databases are kept in data/pre-restore-<time>/.")
	if !yes {
		fmt.Print("Type yes to continue: ")
		var answer string
		_, _ = fmt.Scanln(&answer)
		if answer != "yes" {
			fmt.Println("Nothing changed.")
			return nil
		}
	}

	res, err := models.RestoreBackup(plan)
	if res != nil {
		fmt.Printf("Restored %s. The replaced databases are in %s.\n", res.Set.Name, res.MovedAside)
		for _, hub := range res.SpokePeers {
			fmt.Printf("This spoke will fetch everything again from %s on its next sync, "+
				"so it also gets the changes made since the backup.\n", hub)
		}
	}
	return err
}
