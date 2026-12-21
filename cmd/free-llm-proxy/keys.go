package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/accesskeys"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/spf13/cobra"
)

func keyCommands(run func(cmd *cobra.Command, action string, args []string) error) *cobra.Command {
	root := &cobra.Command{Use: "keys", Short: "Manage private API keys"}
	for _, action := range []struct{ name, description string }{
		{"list", "List private key names, creation dates and request limits"},
		{"create", "Create a private key and print its secret once"},
		{"rotate", "Replace a private key and print the new secret once"},
		{"revoke", "Revoke a private key"},
		{"limit", "Set the requests per minute for a private key"},
	} {
		command := &cobra.Command{
			Use: action.name + " <name>", Short: action.description,
			Args: cobra.ExactArgs(1), SilenceUsage: true, SilenceErrors: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				return run(cmd, action.name, args)
			},
		}
		if action.name == "list" {
			command.Use = "list"
			command.Args = cobra.NoArgs
		}
		if action.name == "limit" {
			command.Use = "limit <name> <requests-per-minute>"
			command.Args = cobra.ExactArgs(2)
		}
		root.AddCommand(command)
	}
	return root
}

func localKeysCommand() *cobra.Command {
	path := config.StateFilePath(accesskeys.Filename)
	root := keyCommands(func(cmd *cobra.Command, action string, args []string) error {
		store := accesskeys.Store(path)
		switch action {
		case "list":
			keys, err := store.List()
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(keys)
		case "revoke":
			return store.Revoke(cmd.Context(), args[0])
		case "limit":
			limit, err := strconv.Atoi(args[1])
			if err != nil || limit <= 0 {
				return errors.New("requests per minute must be a positive integer")
			}
			return store.SetLimit(cmd.Context(), args[0], limit)
		default:
			key, err := store.Issue(cmd.Context(), args[0], action == "rotate")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), key)
			return err
		}
	})
	root.PersistentFlags().StringVar(&path, "file", path, "managed API key store")
	for _, action := range []string{"seed", "accepts"} {
		root.AddCommand(&cobra.Command{
			Use: action, Hidden: true, Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
			RunE: func(cmd *cobra.Command, _ []string) error {
				scanner := bufio.NewScanner(io.LimitReader(cmd.InOrStdin(), 4096))
				if !scanner.Scan() {
					return errors.New("missing API key on stdin")
				}
				key := strings.TrimSpace(scanner.Text())
				store := accesskeys.Store(path)
				if action == "seed" {
					return store.Seed(cmd.Context(), key)
				}
				if !store.Accepts(key, "") {
					return errors.New("the original API key has been replaced or revoked")
				}
				return nil
			},
		})
	}
	return root
}
