package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/canonical/microcluster/v3/microcluster"
	microTypes "github.com/canonical/microcluster/v3/microcluster/types"
	"github.com/spf13/cobra"

	"github.com/canonical/microcloud/microcloud/api"
	"github.com/canonical/microcloud/microcloud/api/types"
	"github.com/canonical/microcloud/microcloud/client"
	"github.com/canonical/microcloud/microcloud/cmd/tui"
	"github.com/canonical/microcloud/microcloud/service"
)

// Warning represents a warning message with a severity level.
type Warning struct {
	Level   StatusLevel
	Message string
}

// Warnings is a list of warnings.
type Warnings []Warning

// Status returns the overall status of the warning list.
// If there are any Error level warnings, the status will be error.
// Otherwise, if there are any Warn level warnings, the status will be warn.
// Finally, the status will be Success, implying no warnings.
func (w Warnings) Status() StatusLevel {
	if len(w) == 0 {
		return Success
	}

	for _, warning := range w {
		if warning.Level == Error {
			return Error
		}
	}

	return Warn
}

// StatusLevel represents the severity level of warnings.
type StatusLevel int

const (
	// Success represents a lack of warnings.
	Success StatusLevel = iota

	// Warn represents a medium severity warning.
	Warn

	// Error represents a critical warning.
	Error
)

// Symbol returns the single-character symbol representing the StatusLevel, color coded.
func (s StatusLevel) Symbol() string {
	switch s {
	case Success:
		return tui.SuccessSymbol()
	case Warn:
		return tui.WarningSymbol()
	case Error:
		return tui.ErrorSymbol()
	}

	return ""
}

// Symbol returns a word representing the StatusLevel, color coded.
func (s StatusLevel) String() string {
	switch s {
	case Success:
		return tui.SuccessColor("HEALTHY", true)
	case Warn:
		return tui.WarningColor("WARNING", true)
	case Error:
		return tui.ErrorColor("ERROR", true)
	}

	return ""
}

type cmdStatus struct {
	common *CmdControl
}

// command returns the subcommand for the deployment status.
func (c *cmdStatus) command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Deployment status with configuration warnings",
		RunE:  c.run,
	}

	return cmd
}

// run runs the subcommand for the deployment status.
func (c *cmdStatus) run(cmd *cobra.Command, args []string) error {
	if len(args) != 0 {
		return cmd.Help()
	}

	cloudApp, err := microcluster.App(microcluster.Args{StateDir: c.common.FlagMicroCloudDir})
	if err != nil {
		return err
	}

	err = cloudApp.Ready(context.Background())
	if err != nil {
		return fmt.Errorf("Failed to wait for MicroCloud to get ready: %w", err)
	}

	status, err := cloudApp.Status(context.Background())
	if err != nil {
		return fmt.Errorf("Failed to get MicroCloud status: %w", err)
	}

	if !status.Ready {
		return errors.New("MicroCloud is uninitialized, run 'microcloud init' first")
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

	services := []types.ServiceType{types.MicroCloud, types.LXD}
	optionalServices := map[types.ServiceType]string{
		types.MicroCeph: api.MicroCephDir,
		types.MicroOVN:  api.MicroOVNDir,
	}

	services, err = cfg.askMissingServices(services, optionalServices)
	if err != nil {
		return err
	}

	// Instantiate a handler for the services.
	sh, err := service.NewHandler(status.Name, status.Address.Addr().String(), c.common.FlagMicroCloudDir, services...)
	if err != nil {
		return err
	}

	cloudClient, err := sh.Services[types.MicroCloud].(*service.CloudService).Client()
	if err != nil {
		return err
	}

	// Query the status API for the cluster.
	statuses, err := client.GetStatus(context.Background(), cloudClient)
	if err != nil {
		return err
	}

	// compile all warning messages.
	warnings := compileWarnings(cfg.name, statuses)

	// Print the warning summary, and all warnings.
	fmt.Println("")
	fmt.Printf(" %s: %s\n", tui.SetColor(tui.Bright, "Status", true), warnings.Status().String())
	fmt.Println("")
	for _, w := range warnings {
		fmt.Printf(" %s %s %s\n", tui.SetColor(tui.Bright, "┃", true), w.Level.Symbol(), w.Message)
	}

	if len(warnings) > 0 {
		fmt.Println("")
	}

	headers := []string{"Name", "Address", "OSDs", "MicroCeph Units", "MicroOVN Units", "Status"}

	statusByName := make(map[string]types.Status, len(statuses))
	var localStatus types.Status
	for _, s := range statuses {
		if s.Name == cfg.name {
			localStatus = s
		}

		statusByName[s.Name] = s
	}

	// Format and colorize cells of the table using a merged cluster view so status run
	// on a non-MicroCeph member still reflects MicroCeph member states from peers.
	referenceStatus := localStatus
	referenceStatus.Clusters = mergedServiceClusters(cfg.name, statuses)

	rows := make([][]string, 0, len(statuses))
	for _, s := range statuses {
		rows = append(rows, formatStatusRow(referenceStatus, s))
	}

	for _, member := range referenceStatus.Clusters[types.MicroCloud] {
		_, ok := statusByName[member.Name]
		if ok {
			continue
		}

		status := types.Status{
			Name:     member.Name,
			Address:  member.Address.Addr().String(),
			Clusters: referenceStatus.Clusters,
		}

		rows = append(rows, formatStatusRow(referenceStatus, status))
	}

	// Sort the rows by the Name column.
	sort.Slice(rows, func(i, j int) bool {
		return rows[i][0] < rows[j][0]
	})

	// Print the table.
	fmt.Println(tui.NewTable(headers, rows))

	return nil
}

// mergedServiceClusters returns the cluster view for each service, preferring the local member's
// view when it runs the service and falling back to a peer's view otherwise.
func mergedServiceClusters(localName string, statuses []types.Status) map[types.ServiceType][]microTypes.ClusterMember {
	allServices := []types.ServiceType{types.LXD, types.MicroCeph, types.MicroOVN, types.MicroCloud}
	serviceClusters := make(map[types.ServiceType][]microTypes.ClusterMember, len(allServices))

	for _, s := range statuses {
		for _, svc := range allServices {
			members, ok := s.Clusters[svc]
			if !ok || len(members) == 0 {
				continue
			}

			if s.Name == localName || len(serviceClusters[svc]) == 0 {
				serviceClusters[svc] = members
			}
		}
	}

	return serviceClusters
}

// compileWarnings returns a set of warnings based on the given set of statuses. The name supplied should be the local cluster name.
func compileWarnings(name string, statuses []types.Status) Warnings {
	// Systems that exist in other clusters but not in MicroCloud.
	unmanagedSystems := map[types.ServiceType]map[string]bool{}

	// Systems that exist in MicroCloud, but not other clusters.
	orphanedSystems := map[types.ServiceType]map[string]bool{}

	// Services that are uninitialized on a system.
	uninstalledServices := map[types.ServiceType][]string{}

	// Services undergoing schema/API upgrades.
	upgradingServices := map[types.ServiceType]bool{}

	// Systems that are offline on at least one service.
	offlineSystems := map[string][]string{}

	osdsConfigured := false
	clusterSize := 0
	osdCount := 0

	// Track which members returned status and which have MicroCeph installed.
	reportedSystems := make(map[string]bool, len(statuses))
	cephInstalled := make(map[string]bool, len(statuses))
	serviceClusters := mergedServiceClusters(name, statuses)

	allServices := []types.ServiceType{types.LXD, types.MicroCeph, types.MicroOVN, types.MicroCloud}
	for _, s := range statuses {
		reportedSystems[s.Name] = true
		_, hasCeph := s.Clusters[types.MicroCeph]
		if hasCeph {
			cephInstalled[s.Name] = true
		}

		osdCount = osdCount + len(s.OSDs)

		for _, service := range allServices {
			members, ok := s.Clusters[service]
			if !ok || len(members) == 0 {
				if uninstalledServices[service] == nil {
					uninstalledServices[service] = []string{}
				}

				uninstalledServices[service] = append(uninstalledServices[service], s.Name)
			}
		}
	}

	clusterSize = len(serviceClusters[types.MicroCloud])
	cloudMembers := make(map[string]bool, clusterSize)
	for _, member := range serviceClusters[types.MicroCloud] {
		cloudMembers[member.Name] = true
	}

	for service, clusterMembers := range serviceClusters {
		for _, member := range clusterMembers {
			if member.Status == microTypes.MemberNeedsUpgrade || member.Status == microTypes.MemberUpgrading {
				upgradingServices[service] = true
			} else if member.Status != microTypes.MemberOnline {
				if offlineSystems[member.Name] == nil {
					offlineSystems[member.Name] = []string{}
				}

				offlineSystems[member.Name] = append(offlineSystems[member.Name], string(service))
			}
		}

		if service == types.MicroCloud {
			continue
		}

		for _, member := range clusterMembers {
			if !cloudMembers[member.Name] {
				if unmanagedSystems[service] == nil {
					unmanagedSystems[service] = map[string]bool{}
				}

				unmanagedSystems[service][member.Name] = true
			}
		}

		if len(clusterMembers) > 0 {
			clusterMap := make(map[string]bool, len(clusterMembers))
			for _, member := range clusterMembers {
				clusterMap[member.Name] = true
			}

			for memberName := range cloudMembers {
				if clusterMap[memberName] {
					continue
				}

				// Members that reported status without MicroCeph installed are intentionally non-MicroCeph members.
				if service == types.MicroCeph && reportedSystems[memberName] && !cephInstalled[memberName] {
					continue
				}

				if orphanedSystems[service] == nil {
					orphanedSystems[service] = map[string]bool{}
				}

				orphanedSystems[service][memberName] = true
			}
		}
	}

	if osdCount > 0 && len(serviceClusters[types.MicroCeph]) > 0 {
		osdsConfigured = true
	}

	// Format the actual warnings based on the collected data.
	warnings := Warnings{}
	if clusterSize < 3 {
		tmpl := tui.Fmt{Arg: "%s: %d systems are required for effective fault tolerance"}
		msg := tui.Printf(tmpl,
			tui.Fmt{Color: tui.Yellow, Arg: "Reliability risk", Bold: true},
			tui.Fmt{Color: tui.Bright, Arg: 3, Bold: true},
		)

		warnings = append(warnings, Warning{Level: Warn, Message: msg})
	}

	if osdCount < 3 && osdsConfigured {
		tmpl := tui.Fmt{Arg: "%s: MicroCeph OSD replication recommends at least %d disks across %d systems"}
		msg := tui.Printf(tmpl,
			tui.Fmt{Color: tui.Yellow, Arg: "Data loss risk", Bold: true},
			tui.Fmt{Color: tui.Bright, Arg: 3, Bold: true},
			tui.Fmt{Color: tui.Bright, Arg: 3, Bold: true},
		)

		warnings = append(warnings, Warning{Level: Warn, Message: msg})
	}

	if len(uninstalledServices[types.LXD]) > 0 {
		tmpl := tui.Fmt{Arg: "LXD is not found on %s"}
		msg := tui.Printf(tmpl, tui.Fmt{Color: tui.Bright, Arg: strings.Join(uninstalledServices[types.LXD], ", "), Bold: true})
		warnings = append(warnings, Warning{Level: Error, Message: msg})
	}

	for service, systems := range orphanedSystems {
		list := make([]string, 0, len(systems))
		for name := range systems {
			list = append(list, name)
		}

		tmpl := tui.Fmt{Arg: "MicroCloud members not found in %s: %s"}
		msg := tui.Printf(tmpl,
			tui.Fmt{Color: tui.Bright, Arg: service, Bold: true},
			tui.Fmt{Color: tui.Bright, Bold: true, Arg: strings.Join(list, ", ")})
		warnings = append(warnings, Warning{Level: Error, Message: msg})
	}

	if !osdsConfigured && len(uninstalledServices[types.MicroCeph]) < clusterSize {
		warnings = append(warnings, Warning{Level: Warn, Message: "No MicroCeph OSDs configured"})
	}

	for name, services := range offlineSystems {
		tmpl := tui.Fmt{Arg: "%s is not available on %s"}
		msg := tui.Printf(tmpl, tui.Fmt{Color: tui.Bright, Bold: true, Arg: strings.Join(services, ", ")}, tui.Fmt{Color: tui.Bright, Bold: true, Arg: name})
		warnings = append(warnings, Warning{Level: Error, Message: msg})
	}

	for service := range upgradingServices {
		tmpl := tui.Fmt{Arg: "%s upgrade in progress"}
		msg := tui.Printf(tmpl, tui.Fmt{Color: tui.Bright, Bold: true, Arg: service})
		warnings = append(warnings, Warning{Level: Warn, Message: msg})
	}

	for service, names := range uninstalledServices {
		if service == types.LXD || service == types.MicroCloud {
			continue
		}

		tmpl := tui.Fmt{Arg: "%s is not found on %s"}
		msg := tui.Printf(tmpl,
			tui.Fmt{Color: tui.Bright, Bold: true, Arg: service},
			tui.Fmt{Color: tui.Bright, Bold: true, Arg: strings.Join(names, ", ")})
		warnings = append(warnings, Warning{Level: Warn, Message: msg})
	}

	for service, systems := range unmanagedSystems {
		list := make([]string, 0, len(systems))
		for name := range systems {
			list = append(list, name)
		}

		tmpl := tui.Fmt{Arg: "Found %s systems not managed by MicroCloud: %s"}
		msg := tui.Printf(tmpl,
			tui.Fmt{Color: tui.Bright, Bold: true, Arg: service},
			tui.Fmt{Color: tui.Bright, Bold: true, Arg: strings.Join(list, ",")})
		warnings = append(warnings, Warning{Level: Warn, Message: msg})
	}

	return warnings
}

// formatStatusRow formats the given status data for a cluster member into a row of the table.
// Also takes the local system's status which will be used as the source of truth for cluster member responsiveness.
func formatStatusRow(localStatus types.Status, s types.Status) []string {
	osds := tui.WarningColor("0", false)
	if len(s.OSDs) > 0 {
		osds = strconv.Itoa(len(s.OSDs))
	}

	cephServices := tui.WarningColor("-", false)

	if len(s.CephServices) > 0 {
		services := make([]string, 0, len(s.CephServices))
		for _, service := range s.CephServices {
			services = append(services, service.Service)
		}

		cephServices = strings.Join(services, ",")
	}

	ovnServices := tui.WarningColor("-", false)
	if len(s.OVNServices) > 0 {
		services := make([]string, 0, len(s.OVNServices))
		for _, service := range s.OVNServices {
			services = append(services, service.Service)
		}

		ovnServices = strings.Join(services, ",")
	}

	if len(s.Clusters[types.MicroOVN]) == 0 {
		ovnServices = tui.ErrorColor("-", false)
	}

	if len(s.Clusters[types.MicroCeph]) == 0 {
		cephServices = tui.ErrorColor("-", false)
		osds = tui.ErrorColor("-", false)
	}

	status := tui.SuccessColor(string(microTypes.MemberOnline), false)
	for _, members := range localStatus.Clusters {
		for _, member := range members {
			if member.Name != s.Name {
				continue
			}

			// Only set the service status to upgrading if no other member has a more urgent status.
			if member.Status == microTypes.MemberUpgrading || member.Status == microTypes.MemberNeedsUpgrade {
				if status == tui.SuccessColor(string(microTypes.MemberOnline), false) {
					status = tui.WarningColor(string(member.Status), false)
				}
			} else if member.Status != microTypes.MemberOnline {
				status = tui.ErrorColor(string(member.Status), false)
			}
		}
	}

	return []string{s.Name, s.Address, osds, cephServices, ovnServices, status}
}
