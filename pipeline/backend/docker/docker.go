// Copyright 2022 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/containerd/errdefs"
	"github.com/docker/go-connections/tlsconfig"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/jsonmessage"
	"github.com/moby/term"
	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
	"golang.org/x/sync/errgroup"

	backend_types "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/shared/httputil"
	"go.woodpecker-ci.org/woodpecker/v3/shared/utils"
)

const (
	containerKillTimeout               = 5 // seconds
	volumeRetryWait      time.Duration = 1 * time.Second
	maxRetry             uint          = 3
	waitMaxRetry         uint          = 10
	waitMaxInterval      time.Duration = 30 * time.Second
)

type docker struct {
	client client.APIClient
	info   system.Info
	config config

	// stepStates tracks steps that were started and whose WaitStep has not
	// returned yet. DestroyStep stores the exit state of such a step before it
	// removes the container, so a WaitStep that only runs after the removal
	// can still report how the step ended.
	stepStatesMu sync.Mutex
	stepStates   map[string]*backend_types.State
}

const (
	EngineName          = "docker"
	networkDriverNAT    = "nat"
	networkDriverBridge = "bridge"
	volumeDriver        = "local"
)

// New returns a new Docker Backend.
func New() backend_types.Backend {
	return &docker{
		client: nil,
	}
}

func (e *docker) Name() string {
	return EngineName
}

func (e *docker) IsAvailable(ctx context.Context) bool {
	if c, ok := ctx.Value(backend_types.CliCommand).(*cli.Command); ok {
		if c.IsSet("backend-docker-host") {
			return true
		}
	}
	_, err := os.Stat("/var/run/docker.sock")
	return err == nil
}

func httpClientOfOpts(dockerCertPath string, verifyTLS bool) (*http.Client, error) {
	if dockerCertPath == "" {
		return nil, nil
	}

	options := tlsconfig.Options{
		CAFile:             filepath.Join(dockerCertPath, "ca.pem"),
		CertFile:           filepath.Join(dockerCertPath, "cert.pem"),
		KeyFile:            filepath.Join(dockerCertPath, "key.pem"),
		InsecureSkipVerify: !verifyTLS,
	}
	tlsConf, err := tlsconfig.Client(options)
	if err != nil {
		return nil, fmt.Errorf("could not create TLS config from docker backend certificates: %w", err)
	}

	// client.WithHost can only configure a plain *http.Transport, so it must not be wrapped.
	return &http.Client{
		Transport:     &http.Transport{TLSClientConfig: tlsConf},
		CheckRedirect: client.CheckRedirect,
	}, nil
}

func (e *docker) Flags() []cli.Flag {
	return Flags
}

// Load new client for Docker Backend using environment variables.
func (e *docker) Load(ctx context.Context) (*backend_types.BackendInfo, error) {
	c, ok := ctx.Value(backend_types.CliCommand).(*cli.Command)
	if !ok {
		return nil, backend_types.ErrNoCliContextFound
	}

	dockerClientOpts := []client.Opt{client.WithUserAgent(httputil.UserAgent("backend-docker"))}
	httpClient, err := httpClientOfOpts(c.String("backend-docker-cert"), c.Bool("backend-docker-tls-verify"))
	if err != nil {
		return nil, err
	}
	if httpClient != nil {
		dockerClientOpts = append(dockerClientOpts, client.WithHTTPClient(httpClient))
	}
	if dockerHost := c.String("backend-docker-host"); dockerHost != "" {
		dockerClientOpts = append(dockerClientOpts, client.WithHost(dockerHost))
	}
	if dockerAPIVersion := c.String("backend-docker-api-version"); dockerAPIVersion != "" {
		dockerClientOpts = append(dockerClientOpts, client.WithAPIVersion(dockerAPIVersion))
	}

	cl, err := client.New(dockerClientOpts...)
	if err != nil {
		return nil, err
	}
	e.client = cl

	info, err := cl.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, err
	}

	e.info = info.Info

	e.config, err = configFromCli(c)
	if err != nil {
		return nil, err
	}

	return &backend_types.BackendInfo{
		Platform: e.info.OSType + "/" + normalizeArchType(e.info.Architecture),
	}, nil
}

func (e *docker) SetupWorkflow(ctx context.Context, conf *backend_types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msg("create workflow environment")

	// VolumeCreate is a no-op if the volume already exists, so remember
	// whether it pre-existed: it may belong to another attempt of the same
	// workflow that is still running, and must not be removed by us (#7828).
	// On any inspect error other than "not found" we assume it existed and
	// let VolumeCreate surface the real error.
	_, inspectErr := e.client.VolumeInspect(ctx, conf.Volume, client.VolumeInspectOptions{})
	volumeExisted := !errdefs.IsNotFound(inspectErr)

	_, err := e.client.VolumeCreate(ctx, client.VolumeCreateOptions{
		Name:   conf.Volume,
		Driver: volumeDriver,
	})
	if err != nil {
		return err
	}

	networkDriver := networkDriverBridge
	if e.info.OSType == "windows" {
		networkDriver = networkDriverNAT
	}
	_, err = e.client.NetworkCreate(ctx, conf.Network, client.NetworkCreateOptions{
		Driver:     networkDriver,
		EnableIPv6: &e.config.enableIPv6,
	})
	if err != nil {
		// Setup failed (e.g. the network already exists because a previous
		// attempt is still running). Only remove the volume if this attempt
		// created it, and never force-remove: a volume in use by the other
		// attempt's containers must stay.
		if !volumeExisted {
			if _, rmErr := e.client.VolumeRemove(ctx, conf.Volume, client.VolumeRemoveOptions{}); rmErr != nil {
				log.Error().Err(rmErr).Msgf("could not remove volume '%s' after failed setup", conf.Volume)
			}
		}
		return err
	}
	return nil
}

func (e *docker) StartStep(ctx context.Context, step *backend_types.Step, taskUUID string) error {
	options, err := parseBackendOptions(step)
	if err != nil {
		log.Error().Err(err).Msg("could not parse backend options")
	}

	log.Trace().Str("taskUUID", taskUUID).Msgf("start step %s", step.Name)

	config, err := e.toConfig(step, options)
	if err != nil {
		return err
	}
	hostConfig, err := toHostConfig(step, &e.config)
	if err != nil {
		return err
	}
	containerName := toContainerName(step)

	// create pull options with encoded authorization credentials.
	pullOpts := client.ImagePullOptions{}
	if step.AuthConfig.Username != "" && step.AuthConfig.Password != "" {
		pullOpts.RegistryAuth, _ = encodeAuthToBase64(step.AuthConfig)
	}

	// automatically pull the latest version of the image if requested
	// by the process configuration.
	if step.Pull {
		responseBody, pErr := e.client.ImagePull(ctx, config.Image, pullOpts)
		if pErr == nil {
			// TODO(1936): show image pull progress in web-ui
			fd, isTerminal := term.GetFdInfo(os.Stdout)
			if err := jsonmessage.DisplayJSONMessagesStream(responseBody, os.Stdout, fd, isTerminal, nil); err != nil {
				log.Error().Err(err).Msg("DisplayJSONMessagesStream")
			}
			responseBody.Close()
		}
		// Fix "Show warning when fail to auth to docker registry"
		// (https://web.archive.org/web/20201023145804/https://github.com/drone/drone/issues/1917)
		if pErr != nil && step.AuthConfig.Password != "" {
			return pErr
		}
	}

	// add default volumes to the host configuration
	hostConfig.Binds = utils.DeduplicateStrings(append(hostConfig.Binds, e.config.volumes...))

	_, err = e.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     config,
		HostConfig: hostConfig,
		Name:       containerName,
	})
	if errdefs.IsNotFound(err) {
		// automatically pull and try to re-create the image if the
		// failure is caused because the image does not exist.
		responseBody, pErr := e.client.ImagePull(ctx, config.Image, pullOpts)
		if pErr != nil {
			return pErr
		}
		// TODO(1936): show image pull progress in web-ui
		fd, isTerminal := term.GetFdInfo(os.Stdout)
		if err := jsonmessage.DisplayJSONMessagesStream(responseBody, os.Stdout, fd, isTerminal, nil); err != nil {
			log.Error().Err(err).Msg("DisplayJSONMessagesStream")
		}
		responseBody.Close()

		_, err = e.client.ContainerCreate(ctx, client.ContainerCreateOptions{
			Config:     config,
			HostConfig: hostConfig,
			Name:       containerName,
		})
	}
	if err != nil {
		return err
	}

	if len(step.NetworkMode) == 0 {
		for _, net := range step.Networks {
			_, err = e.client.NetworkConnect(ctx, net.Name, client.NetworkConnectOptions{
				EndpointConfig: &network.EndpointSettings{
					Aliases: net.Aliases,
				},
				Container: containerName,
			})
			if err != nil {
				return err
			}
		}

		// join the container to an existing network
		if e.config.network != "" {
			_, err = e.client.NetworkConnect(ctx, e.config.network, client.NetworkConnectOptions{
				Container: containerName,
			})
			if err != nil {
				return err
			}
		}
	}

	if _, err = e.client.ContainerStart(ctx, containerName, client.ContainerStartOptions{}); err != nil {
		return err
	}
	e.trackStep(containerName)
	return nil
}

// trackStep marks a started container as waiting for its WaitStep to finish.
func (e *docker) trackStep(containerName string) {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	if e.stepStates == nil {
		e.stepStates = make(map[string]*backend_types.State)
	}
	e.stepStates[containerName] = nil
}

// untrackStep forgets a container and returns the state DestroyStep recorded for it, if any.
func (e *docker) untrackStep(containerName string) *backend_types.State {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	st := e.stepStates[containerName]
	delete(e.stepStates, containerName)
	return st
}

// recordStepState stores the state of a tracked container. Containers that are
// not tracked (WaitStep already returned) are ignored, so nothing piles up.
func (e *docker) recordStepState(containerName string, st *backend_types.State) {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	if _, ok := e.stepStates[containerName]; ok {
		e.stepStates[containerName] = st
	}
}

func (e *docker) isStepTracked(containerName string) bool {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	_, ok := e.stepStates[containerName]
	return ok
}

func stateFromInspect(info client.ContainerInspectResult) *backend_types.State {
	exitCode := info.Container.State.ExitCode
	// Windows Docker may return 4294967295 for abnormal exits.
	if int64(exitCode) == int64(math.MaxUint32) {
		exitCode = -1
	}

	return &backend_types.State{
		Exited:    true,
		ExitCode:  exitCode,
		OOMKilled: info.Container.State.OOMKilled,
	}
}

func (e *docker) WaitStep(ctx context.Context, step *backend_types.Step, taskUUID string) (*backend_types.State, error) {
	log := log.Logger.With().Str("taskUUID", taskUUID).Str("stepUUID", step.UUID).Logger()
	log.Trace().Msgf("wait for step %s", step.Name)

	containerName := toContainerName(step)

	// If the container is removed by DestroyStep before we get to wait for it
	// (a detached step whose log stream closed late), fall back to the state
	// DestroyStep recorded instead of failing with "no such container".
	defer e.untrackStep(containerName)
	removed := func(err error) (*backend_types.State, error) {
		if errdefs.IsNotFound(err) {
			if st := e.untrackStep(containerName); st != nil {
				log.Debug().Msgf("container of step %s was removed before wait, using recorded state", step.Name)
				return st, nil
			}
		}
		return nil, err
	}

	// Use WithMaxTries, not WithMaxElapsedTime: the long poll duration must not count against the retry budget.
	var removedState *backend_types.State
	if _, err := backoff.Retry(ctx, func() (any, error) {
		wait := e.client.ContainerWait(ctx, containerName, client.ContainerWaitOptions{})
		select {
		case resp := <-wait.Result:
			log.Trace().Msgf("ContainerWait returned with resp: %v", resp)
			if resp.Error != nil {
				return nil, backoff.Permanent(fmt.Errorf("ContainerWait error: %s", resp.Error.Message))
			}
			return nil, nil
		case err := <-wait.Error:
			log.Trace().Msgf("ContainerWait returned with err: %v", err)
			if ctx.Err() != nil {
				return nil, backoff.Permanent(ctx.Err())
			}
			if isErrContainerNotFoundOrNotRunning(err) {
				if st, rerr := removed(err); rerr == nil {
					removedState = st
					return nil, nil
				}
				return nil, backoff.Permanent(err)
			}
			return nil, err
		case <-ctx.Done():
			return nil, backoff.Permanent(ctx.Err())
		}
	}, backoff.WithMaxTries(waitMaxRetry), backoff.WithMaxElapsedTime(0), backoff.WithBackOff(&backoff.ExponentialBackOff{
		InitialInterval: volumeRetryWait,
		Multiplier:      2, //nolint:mnd
		MaxInterval:     waitMaxInterval,
	}), backoff.WithNotify(func(err error, delay time.Duration) {
		log.Warn().Err(err).Dur("backoff", delay).Msg("ContainerWait failed, retrying with backoff")
	})); err != nil {
		return nil, err
	}

	if removedState != nil {
		return removedState, nil
	}

	info, err := e.client.ContainerInspect(ctx, containerName, client.ContainerInspectOptions{})
	if err != nil {
		return removed(err)
	}

	return stateFromInspect(info), nil
}

func (e *docker) TailStep(ctx context.Context, step *backend_types.Step, taskUUID string) (io.ReadCloser, error) {
	log.Trace().Str("taskUUID", taskUUID).Msgf("tail logs of step %s", step.Name)

	logs, err := e.client.ContainerLogs(ctx, toContainerName(step), client.ContainerLogsOptions{
		Follow:     true,
		ShowStdout: true,
		ShowStderr: true,
		Details:    false,
		Timestamps: false,
	})
	if err != nil {
		return nil, err
	}
	rc, wc := io.Pipe()

	// de multiplex 'logs' who contains two streams, previously multiplexed together using StdWriter
	go func() {
		_, _ = stdcopy.StdCopy(wc, wc, logs)
		_ = logs.Close()
		_ = wc.Close()
	}()
	return rc, nil
}

func (e *docker) DestroyStep(ctx context.Context, step *backend_types.Step, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msgf("stop step %s", step.Name)

	containerName := toContainerName(step)
	var stopErr error

	// we first signal to the container to stop ...
	if _, err := e.client.ContainerStop(ctx, containerName, client.ContainerStopOptions{
		Timeout: new(int(e.config.stopTimeout)),
	}); err != nil && !isErrContainerNotFoundOrNotRunning(err) {
		// we do not return error yet as we try to kill it first
		stopErr = fmt.Errorf("could not stop container '%s': %w", step.Name, err)
	}

	// ... and if stop does not work just force kill it
	if _, err := e.client.ContainerKill(ctx, containerName, client.ContainerKillOptions{
		Signal: "9",
	}); err != nil && !isErrContainerNotFoundOrNotRunning(err) {
		return errors.Join(stopErr, fmt.Errorf("could not kill container '%s': %w", step.Name, err))
	}

	// A step that is still being waited on (a detached step stopped by the
	// workflow teardown) may call WaitStep only after the container is gone.
	// Keep its final state so WaitStep can still report it.
	if e.isStepTracked(containerName) {
		if info, err := e.client.ContainerInspect(ctx, containerName, client.ContainerInspectOptions{}); err == nil {
			e.recordStepState(containerName, stateFromInspect(info))
		}
	}

	// now we clean up files left
	if _, err := e.client.ContainerRemove(ctx, containerName, removeOpts); err != nil && !isErrContainerNotFoundOrNotRunning(err) {
		return fmt.Errorf("could not remove container '%s': %w", step.Name, err)
	}

	return nil
}

func (e *docker) DestroyWorkflow(ctx context.Context, conf *backend_types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msgf("delete workflow environment")

	errWG := errgroup.Group{}

	for _, stage := range conf.Stages {
		for _, step := range stage.Steps {
			errWG.Go(func() error {
				return e.DestroyStep(ctx, step, taskUUID)
			})
		}
	}

	if err := errWG.Wait(); err != nil {
		log.Error().Err(err).Msgf("could not destroy all containers")
	}

	_, err := backoff.Retry(ctx, func() (any, error) {
		_, err := e.client.VolumeRemove(ctx, conf.Volume, client.VolumeRemoveOptions{
			Force: true,
		})
		if err == nil || !isErrVolumeInUse(err) {
			// if it worked or if we have no "in use error" do not retry
			return nil, nil
		}
		return nil, err
	}, backoff.WithMaxTries(maxRetry), backoff.WithBackOff(&backoff.ExponentialBackOff{
		InitialInterval: volumeRetryWait,
		Multiplier:      2, //nolint:mnd
	}))
	if err != nil {
		log.Error().Err(err).Msgf("could not remove volume '%s'", conf.Volume)
	}

	if _, err := e.client.NetworkRemove(ctx, conf.Network, client.NetworkRemoveOptions{}); err != nil {
		log.Error().Err(err).Msgf("could not remove network '%s'", conf.Network)
	}
	return nil
}

var removeOpts = client.ContainerRemoveOptions{
	RemoveVolumes: true,
	RemoveLinks:   false,
	Force:         false,
}

// normalizeArchType converts the arch type reported by docker info into
// the runtime.GOARCH format
// TODO: find out if we we need to convert other arch types too
func normalizeArchType(s string) string {
	switch s {
	case "x86_64":
		return "amd64"
	case "aarch64":
		return "arm64"
	default:
		return s
	}
}
