package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/canonical/lxd/client"
	lxdAPI "github.com/canonical/lxd/shared/api"
	cli "github.com/canonical/lxd/shared/cmd"
	"github.com/canonical/microcluster/v3/microcluster"
	"github.com/spf13/cobra"

	"github.com/canonical/microcloud/microcloud/api"
	"github.com/canonical/microcloud/microcloud/api/types"
	cloudClient "github.com/canonical/microcloud/microcloud/client"
	"github.com/canonical/microcloud/microcloud/cmd/tui"
	"github.com/canonical/microcloud/microcloud/multicast"
	"github.com/canonical/microcloud/microcloud/service"
)

type cmdServices struct {
	common *CmdControl
}

// command returns the subcommand to manage MicroCloud services.
func (c *cmdServices) command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Manage MicroCloud services",
		RunE:  func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}

	var cmdServiceList = cmdServiceList{common: c.common}
	cmd.AddCommand(cmdServiceList.command())

	var cmdServiceAdd = cmdServiceAdd{common: c.common}
	cmd.AddCommand(cmdServiceAdd.command())

	return cmd
}

type cmdServiceList struct {
	common *CmdControl
}

// command returns the subcommand to list MicroCloud services.
func (c *cmdServiceList) command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List MicroCloud services and their cluster members",
		RunE:  c.run,
	}

	return cmd
}

// run runs the subcommand to list MicroCloud services.
func (c *cmdServiceList) run(cmd *cobra.Command, args []string) error {
	if len(args) != 0 {
		return cmd.Help()
	}

	// Get a microcluster client so we can get state information.
	cloudApp, err := microcluster.App(microcluster.Args{StateDir: c.common.FlagMicroCloudDir})
	if err != nil {
		return err
	}

	err = cloudApp.Ready(context.Background())
	if err != nil {
		return fmt.Errorf("Failed to wait for MicroCloud to get ready: %w", err)
	}

	// Fetch the name and address, and ensure we're initialized.
	status, err := cloudApp.Status(context.Background())
	if err != nil {
		return fmt.Errorf("Failed to get MicroCloud status: %w", err)
	}

	if !status.Ready {
		return errors.New("MicroCloud is uninitialized, run 'microcloud init' first")
	}

	services := []types.ServiceType{types.MicroCloud, types.LXD}
	optionalServices := map[types.ServiceType]string{
		types.MicroCeph: api.MicroCephDir,
		types.MicroOVN:  api.MicroOVNDir,
	}

	cfg := initConfig{
		autoSetup: true,
		bootstrap: false,
		common:    c.common,
		asker:     c.common.asker,
		systems:   map[string]InitSystem{},
		state:     map[string]service.SystemInformation{},
	}

	cfg.name = status.Name
	cfg.address = status.Address.Addr().String()

	services, err = cfg.askMissingServices(services, optionalServices)
	if err != nil {
		return err
	}

	// Instantiate a handler for the services.
	s, err := service.NewHandler(status.Name, status.Address.Addr().String(), c.common.FlagMicroCloudDir, services...)
	if err != nil {
		return err
	}

	mu := sync.Mutex{}
	header := []string{"NAME", "ADDRESS", "ROLE", "STATUS"}
	allClusters := map[types.ServiceType][][]string{}
	err = s.RunConcurrent("", "", func(s service.Service) error {
		var err error
		var data [][]string
		var m *microcluster.MicroCluster
		var lxd lxd.InstanceServer
		switch s.Type() {
		case types.LXD:
			lxd, err = s.(*service.LXDService).Client(context.Background())
			if err != nil {
				return err
			}

		case types.MicroCeph:
			m = s.(*service.CephService).Microcluster()
		case types.MicroOVN:
			m = s.(*service.OVNService).Microcluster()
		case types.MicroCloud:
			m = s.(*service.CloudService).Microcluster()
		}

		if m != nil {
			clusterMembers, err := m.GetClusterMembers(context.Background())
			if err != nil && !lxdAPI.StatusErrorCheck(err, http.StatusServiceUnavailable) {
				return err
			}

			if len(clusterMembers) != 0 {
				data = make([][]string, len(clusterMembers))
				for i, clusterMember := range clusterMembers {
					data[i] = []string{clusterMember.Name, clusterMember.Address.String(), clusterMember.Role, string(clusterMember.Status)}
				}

				sort.Sort(cli.SortColumnsNaturally(data))
			}
		} else if lxd != nil {
			server, _, err := lxd.GetServer()
			if err != nil {
				return err
			}

			if server.Environment.ServerClustered {
				clusterMembers, err := lxd.GetClusterMembers()
				if err != nil {
					return err
				}

				data = make([][]string, len(clusterMembers))
				for i, clusterMember := range clusterMembers {
					data[i] = []string{clusterMember.ServerName, clusterMember.URL, strings.Join(clusterMember.Roles, "\n"), string(clusterMember.Status)}
				}

				sort.Sort(cli.SortColumnsNaturally(data))
			}
		}

		mu.Lock()
		allClusters[s.Type()] = data
		mu.Unlock()

		return nil
	})
	if err != nil {
		return err
	}

	for serviceType, data := range allClusters {
		if len(data) == 0 {
			fmt.Printf("%s: Not initialized\n", serviceType)
		} else {
			fmt.Printf("%s:\n", serviceType)
			fmt.Println(tui.NewTable(header, data))
		}
	}

	return nil
}

type cmdServiceAdd struct {
	common *CmdControl
}

// command returns the subcommand to add services to MicroCloud.
func (c *cmdServiceAdd) command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add new services to the existing MicroCloud",
		RunE:  c.run,
	}

	return cmd
}

// run runs the subcommand to add services to MicroCloud.
func (c *cmdServiceAdd) run(cmd *cobra.Command, args []string) error {
	if len(args) != 0 {
		return cmd.Help()
	}

	fmt.Println("Waiting for services to start ...")
	err := checkInitialized(c.common.FlagMicroCloudDir, true, false)
	if err != nil {
		return err
	}

	cfg := initConfig{
		// Set bootstrap to true because we are setting up a new cluster for new services.
		bootstrap: true,
		setupMany: true,
		common:    c.common,
		asker:     c.common.asker,
		systems:   map[string]InitSystem{},
		state:     map[string]service.SystemInformation{},
	}

	// Get a microcluster client so we can get state information.
	cloudApp, err := microcluster.App(microcluster.Args{StateDir: c.common.FlagMicroCloudDir})
	if err != nil {
		return err
	}

	// Fetch the name and address, and ensure we're initialized.
	status, err := cloudApp.Status(context.Background())
	if err != nil {
		return fmt.Errorf("Failed to get MicroCloud status: %w", err)
	}

	cfg.name = status.Name
	cfg.address = status.Address.Addr().String()
	// enable auto setup to skip lookup related questions.
	cfg.autoSetup = true
	err = cfg.askAddress("")
	if err != nil {
		return err
	}

	cfg.autoSetup = false
	installedServices := []types.ServiceType{types.MicroCloud, types.LXD}
	optionalServices := map[types.ServiceType]string{
		types.MicroCeph: api.MicroCephDir,
		types.MicroOVN:  api.MicroOVNDir,
	}

	// Set the auto flag to true so that we automatically omit any services that aren't installed.
	installedServices, err = cfg.askMissingServices(installedServices, optionalServices)
	if err != nil {
		return err
	}

	// Instantiate a handler for the services.
	s, err := service.NewHandler(cfg.name, cfg.address, c.common.FlagMicroCloudDir, installedServices...)
	if err != nil {
		return err
	}

	services := make(map[types.ServiceType]string, len(installedServices))
	for _, s := range s.Services {
		version, err := s.GetVersion(context.Background())
		if err != nil {
			return err
		}

		services[s.Type()] = version
	}

	localCloudClient, err := s.Services[types.MicroCloud].(*service.CloudService).Client()
	if err != nil {
		return err
	}

	statuses, err := cloudClient.GetStatus(context.Background(), localCloudClient)
	if err != nil {
		return err
	}

	peerServices := serviceAddPeerServices(services, statuses)

	state, err := s.CollectSystemInformation(context.Background(), multicast.ServerInfo{Name: cfg.name, Address: cfg.address, Services: services})
	if err != nil {
		return err
	}

	cfg.state[cfg.name] = *state
	// Create an InitSystem map to carry through the interactive setup.
	clusters := cfg.state[cfg.name].ExistingServices
	for name, address := range clusters[types.MicroCloud] {
		memberServices := services
		if name != cfg.name {
			detected, ok := peerServices[name]
			if ok {
				memberServices = detected
			}
		}

		cfg.systems[name] = InitSystem{
			ServerInfo: multicast.ServerInfo{
				Name:     name,
				Address:  address,
				Services: memberServices,
			},
		}
	}

	for _, system := range cfg.systems {
		if system.ServerInfo.Name == "" || system.ServerInfo.Name == cfg.name {
			continue
		}

		state, err := s.CollectSystemInformation(context.Background(), system.ServerInfo)
		if err != nil {
			return err
		}

		cfg.state[system.ServerInfo.Name] = *state
	}

	askClusteredServices, err := pendingServicesToAdd(s.Name, services, cfg.systems, cfg.state)
	if err != nil {
		return err
	}

	if len(askClusteredServices) == 0 {
		return errors.New("All services have already been set up")
	}

	err = cfg.askClustered(s, askClusteredServices)
	if err != nil {
		return err
	}

	// Go through the normal setup for disks and networks if necessary.
	if askClusteredServices[types.MicroCeph] != "" {
		err := cfg.askDisks(s)
		if err != nil {
			return err
		}
	}

	if askClusteredServices[types.MicroOVN] != "" {
		err := cfg.askNetwork(s)
		if err != nil {
			return err
		}
	}

	err = cfg.setupCluster(s)
	if err != nil {
		return err
	}

	fmt.Println(tui.SuccessColor("MicroCloud is ready", true))
	return nil
}

// serviceAddPeerServices derives each peer's installed services from cluster status responses.
// A service is considered installed on a peer when its key is present in Status.Clusters.
func serviceAddPeerServices(localServices map[types.ServiceType]string, statuses []types.Status) map[string]map[types.ServiceType]string {
	peerServices := make(map[string]map[types.ServiceType]string, len(statuses))
	for _, st := range statuses {
		installed := make(map[types.ServiceType]string, len(localServices))
		for svcType, version := range localServices {
			_, ok := st.Clusters[svcType]
			if ok {
				installed[svcType] = version
			}
		}

		peerServices[st.Name] = installed
	}

	return peerServices
}

// pendingServicesToAdd determines which optional services installed on the local node still need
// to be configured on at least one member that has that service installed.
func pendingServicesToAdd(
	localName string,
	localServices map[types.ServiceType]string,
	systems map[string]InitSystem,
	states map[string]service.SystemInformation,
) (map[types.ServiceType]string, error) {
	askClusteredServices := map[types.ServiceType]string{}
	localState := states[localName]

	for name, state := range states {
		if len(state.ExistingServices[types.LXD]) != len(localState.ExistingServices[types.LXD]) || len(state.ExistingServices[types.LXD]) <= 0 {
			return nil, errors.New("Unable to add services. Some systems are not part of the LXD cluster")
		}

		memberServices := systems[name].ServerInfo.Services
		for _, optionalService := range []types.ServiceType{types.MicroCeph, types.MicroOVN} {
			if localServices[optionalService] == "" {
				continue
			}

			if len(memberServices) > 0 && memberServices[optionalService] == "" {
				continue
			}

			if len(state.ExistingServices[optionalService]) <= 0 {
				askClusteredServices[optionalService] = localServices[optionalService]
			}
		}
	}

	return askClusteredServices, nil
}
