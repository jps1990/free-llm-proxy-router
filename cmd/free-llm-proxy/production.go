package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/accesskeys"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/spf13/cobra"
)

const productionLabel = "ca.kaiserdata.free-llm-router.production"
const productionStateDir = "/home/nonroot/.config/free-llm-proxy-router"

const productionDockerfile = `FROM gcr.io/distroless/static:nonroot
WORKDIR /app
COPY --chown=31070:31070 free-llm-proxy /app/
COPY --chown=31070:31070 configs/ /app/configs/
ENV HOME=/home/nonroot XDG_CONFIG_HOME=/home/nonroot/.config
COPY --chown=31070:31070 state/ /home/nonroot/.config/free-llm-proxy-router/
USER 31070:31070
EXPOSE 8080
ENTRYPOINT ["/app/free-llm-proxy", "--host", "0.0.0.0", "--port", "8080", "--require-auth"]
`

type productionStatus struct {
	ID          string `json:"-"`
	State       string `json:"-"`
	Port        int    `json:"port"`
	Address     string `json:"address,omitempty"`
	HasKey      bool   `json:"has_key"`
	ManagedKeys bool   `json:"managed_keys"`
	Active      bool   `json:"running"`
}

type productionTarget struct {
	context string
}

func productionCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "production", Short: "Manage the authenticated Docker router", SilenceUsage: true, SilenceErrors: true}
	var target productionTarget
	cmd.PersistentFlags().StringVar(&target.context, "context", "", "Docker context for a remote Linux server over SSH")
	var port int
	var strategy, address string
	var jsonOutput bool
	start := &cobra.Command{
		Use: "start", Short: "Build and start the Docker router", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			state, err := target.start(cmd.Context(), port, strategy, address)
			if err != nil {
				return err
			}
			if !jsonOutput {
				fmt.Fprintf(cmd.OutOrStdout(), "Production API: %s/v1\nManage private keys with the production keys command.\n", state.Address)
				return nil
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(state)
		},
	}
	start.Flags().IntVar(&port, "port", 8080, "port on the Docker host")
	start.Flags().StringVar(&strategy, "strategy", "adaptive", "routing strategy")
	start.Flags().StringVar(&address, "url", "", "HTTPS address served by the host's reverse proxy")
	start.Flags().BoolVar(&jsonOutput, "json", false, "print the resulting state as JSON")
	cmd.AddCommand(start,
		keyCommands(func(cmd *cobra.Command, action string, args []string) error {
			state, err := target.status(cmd.Context())
			if err != nil {
				return err
			}
			if !state.ManagedKeys {
				return errors.New("start the router with the updated Docker image to manage its keys")
			}
			output, err := target.execKeys(cmd.Context(), nil, append([]string{action}, args...)...)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), output)
			return err
		}),
		&cobra.Command{
			Use: "status", Short: "Read Docker router status", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				state, err := target.status(cmd.Context())
				if err != nil {
					return err
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(state)
			},
		},
		&cobra.Command{
			Use: "stop", Short: "Stop the Docker router", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				state, err := target.status(cmd.Context())
				if err != nil || !state.Active {
					return err
				}
				_, err = target.docker(cmd.Context(), nil, "container", "stop", state.ID)
				return err
			},
		},
		&cobra.Command{
			Use: "key", Short: "Print the private key to use in your API client", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				key, err := target.readKey()
				if err != nil {
					return err
				}
				state, err := target.status(cmd.Context())
				if err != nil {
					return err
				}
				if state.ManagedKeys {
					if _, err := target.execKeys(cmd.Context(), strings.NewReader(key), "accepts"); err != nil {
						return err
					}
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), key)
				return err
			},
		},
		&cobra.Command{
			Use: "check <https-url>", Short: "Verify a remote router using a key read from stdin", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				scanner := bufio.NewScanner(io.LimitReader(cmd.InOrStdin(), 4096))
				if !scanner.Scan() {
					return errors.New("Enter the private API key.")
				}
				address, err := checkProductionURL(cmd.Context(), args[0], scanner.Text(), productionHTTPClient())
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), address)
				return err
			},
		},
	)
	for _, subcommand := range cmd.Commands() {
		subcommand.SilenceUsage = true
		subcommand.SilenceErrors = true
	}
	return cmd
}

func (target productionTarget) keyPath() string {
	if target.context == "" {
		return config.StateFilePath("production.key")
	}
	return config.StateFilePath(target.name() + ".key")
}

func (target productionTarget) readKey() (string, error) {
	path := target.keyPath()
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return "", errors.New("The production key must be a private file (0600).")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(raw))
	decoded, err := hex.DecodeString(strings.TrimPrefix(key, "flr_"))
	if err != nil || len(decoded) != 32 || !strings.HasPrefix(key, "flr_") {
		return "", errors.New("The production key file is invalid.")
	}
	return key, nil
}

func (target productionTarget) ensureKey() (string, error) {
	key, err := target.readKey()
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	dir := filepath.Dir(target.keyPath())
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, ".production-key-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, writeErr := fmt.Fprintln(file, "flr_"+hex.EncodeToString(secret))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return "", err
	}
	if err := os.Link(file.Name(), target.keyPath()); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return target.readKey()
}

func (target productionTarget) name() string {
	identity := filepath.Clean(config.NewConfigDir())
	if target.context != "" {
		identity += "\x00" + target.context
	}
	digest := sha256.Sum256([]byte(identity))
	return fmt.Sprintf("free-llm-router-production-%x", digest[:6])
}

func (target productionTarget) docker(ctx context.Context, env []string, args ...string) (string, error) {
	return target.dockerInput(ctx, nil, env, args...)
}

func (target productionTarget) dockerInput(ctx context.Context, input io.Reader, env []string, args ...string) (string, error) {
	if target.context != "" {
		args = append([]string{"--context", target.context}, args...)
	}
	command := exec.CommandContext(ctx, "docker", args...)
	command.Env = append(os.Environ(), env...)
	command.Stdin = input
	output, err := command.Output()
	if err == nil {
		return strings.TrimSpace(string(output)), nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("Docker is not installed.")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		detail := strings.TrimSpace(string(exit.Stderr))
		for _, entry := range env {
			_, value, _ := strings.Cut(entry, "=")
			if value != "" {
				detail = strings.ReplaceAll(detail, value, "[redacted]")
			}
		}
		if detail != "" {
			return "", fmt.Errorf("Docker: %s", detail)
		}
	}
	return "", fmt.Errorf("Docker: %w", err)
}

func (target productionTarget) execKeys(ctx context.Context, input io.Reader, args ...string) (string, error) {
	options := []string{"run", "--rm", "--interactive", "--network", "none", "--log-driver", "none",
		"--mount", "source=" + target.name() + ",target=" + productionStateDir,
		"--entrypoint", "/app/free-llm-proxy", target.name() + ":local", "keys",
		"--file", productionStateDir + "/" + accesskeys.Filename}
	return target.dockerInput(ctx, input, nil, append(options, args...)...)
}

func (target productionTarget) endpoint(ctx context.Context) (string, error) {
	endpoint := os.Getenv("DOCKER_HOST")
	if target.context != "" || endpoint == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		args := []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"}
		if target.context != "" {
			args = append(args, target.context)
		}
		var err error
		endpoint, err = target.docker(ctx, nil, args...)
		if err != nil {
			return "", err
		}
	}
	if strings.HasPrefix(endpoint, "unix://") || (target.context != "" && strings.HasPrefix(endpoint, "ssh://")) {
		return endpoint, nil
	}
	return "", errors.New("Choose a local Docker daemon or name a remote SSH context.")
}

func (target productionTarget) status(ctx context.Context) (productionStatus, error) {
	if _, err := target.endpoint(ctx); err != nil {
		return productionStatus{}, err
	}
	return target.containerStatus(ctx)
}

func (target productionTarget) containerStatus(ctx context.Context) (productionStatus, error) {
	var state productionStatus
	name := target.name()
	output, err := target.docker(ctx, nil, "container", "ls", "--all", "--no-trunc",
		"--filter", "name=^/"+name+"$", "--filter", "label="+productionLabel+"="+name,
		"--format", `{{.ID}} {{.State}} {{.Label "ca.kaiserdata.free-llm-router.port"}} {{.Label "ca.kaiserdata.free-llm-router.address"}} {{.Label "ca.kaiserdata.free-llm-router.keys"}}`)
	if err != nil {
		return state, err
	}
	if fields := strings.Fields(output); len(fields) >= 3 {
		state.ID, state.State = fields[0], fields[1]
		state.Port, _ = strconv.Atoi(fields[2])
		state.Active = state.State == "running" || state.State == "restarting"
		state.Address = "http://127.0.0.1:" + strconv.Itoa(state.Port)
		if len(fields) >= 4 {
			state.Address = fields[3]
		}
		state.ManagedKeys = len(fields) == 5 && fields[4] == "1"
	}
	_, err = target.readKey()
	state.HasKey = err == nil
	return state, nil
}

func (target productionTarget) start(ctx context.Context, port int, strategy, publicURL string) (productionStatus, error) {
	if runtime.GOOS != "linux" {
		return productionStatus{}, errors.New("The production Docker launcher requires Linux.")
	}
	if port < 1 || port > 65535 {
		return productionStatus{}, errors.New("Choose a port between 1 and 65535.")
	}
	endpoint, err := target.endpoint(ctx)
	if err != nil {
		return productionStatus{}, err
	}
	if strings.HasPrefix(endpoint, "ssh://") && strings.TrimSpace(publicURL) == "" {
		return productionStatus{}, errors.New("Enter the public HTTPS URL for the remote Docker host.")
	}
	address := "http://127.0.0.1:" + strconv.Itoa(port)
	if strings.TrimSpace(publicURL) != "" {
		address, err = productionOrigin(publicURL)
		if err != nil {
			return productionStatus{}, err
		}
	}
	state, err := target.containerStatus(ctx)
	if err != nil {
		return productionStatus{}, err
	}
	if state.Active && (state.Port != port || state.Address != address) {
		return productionStatus{}, errors.New("Stop the Docker router before changing its port or URL.")
	}
	if state.Active {
		return state, waitForProtectedProduction(ctx, address)
	}

	cfg, err := config.Load(config.FindDataFile("config.example.yaml", ""))
	if err != nil {
		return productionStatus{}, err
	}
	if strings.HasPrefix(endpoint, "ssh://") {
		platform, err := target.docker(ctx, nil, "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
		if err != nil {
			return productionStatus{}, err
		}
		if platform != "linux/"+runtime.GOARCH {
			return productionStatus{}, errors.New("The remote Docker host must use the same Linux architecture.")
		}
	}
	name := target.name()
	image := name + ":local"
	if err := target.buildImage(ctx, image); err != nil {
		return productionStatus{}, err
	}
	key, err := target.ensureKey()
	if err != nil {
		return productionStatus{}, err
	}
	if _, err := target.execKeys(ctx, strings.NewReader(key), "seed"); err != nil {
		return productionStatus{}, err
	}
	if state.ID != "" {
		if _, err := target.docker(ctx, nil, "container", "rm", state.ID); err != nil {
			return productionStatus{}, err
		}
	}

	args := []string{"run", "--detach", "--name", name, "--restart", "unless-stopped",
		"--label", productionLabel + "=" + name, "--label", "ca.kaiserdata.free-llm-router.port=" + strconv.Itoa(port),
		"--label", "ca.kaiserdata.free-llm-router.address=" + address,
		"--label", "ca.kaiserdata.free-llm-router.keys=1",
		"--publish", fmt.Sprintf("127.0.0.1:%d:8080", port), "--mount",
		"source=" + name + ",target=" + productionStateDir}
	var env []string
	for _, provider := range cfg.Providers {
		for _, credential := range provider.KeyEnvironment() {
			args = append(args, "--env", credential.Name)
			env = append(env, credential.Name+"="+credential.Value)
		}
	}
	id, err := target.docker(ctx, env, append(args, image, "--strategy", strategy, "--auth-keys", productionStateDir+"/"+accesskeys.Filename)...)
	if err != nil {
		return productionStatus{}, err
	}
	if err := waitForProtectedProduction(ctx, address); err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, stopErr := target.docker(cleanup, nil, "container", "stop", id)
		return productionStatus{}, errors.Join(err, stopErr)
	}
	return productionStatus{ID: id, Port: port, Address: address, HasKey: true, ManagedKeys: true, Active: true}, nil
}

func (target productionTarget) buildImage(ctx context.Context, image string) error {
	dir, err := os.MkdirTemp("", "free-llm-router-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for _, subdir := range []string{"configs", "state"} {
		if err := os.Mkdir(filepath.Join(dir, subdir), 0755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(productionDockerfile), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "state", ".keep"), nil, 0644); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	files := map[string]string{"free-llm-proxy": executable}
	for _, name := range []string{"config.example.yaml", "catalog.json", "capabilities.yaml", "families.yaml"} {
		files[filepath.Join("configs", name)] = config.FindDataFile(name, "")
	}
	for destination, source := range files {
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		mode := os.FileMode(0644)
		if destination == "free-llm-proxy" {
			mode = 0755
		}
		if err := os.WriteFile(filepath.Join(dir, destination), data, mode); err != nil {
			return err
		}
	}
	_, err = target.docker(ctx, nil, "build", "--quiet", "--tag", image, dir)
	return err
}
