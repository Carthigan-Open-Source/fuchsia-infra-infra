// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"log"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"go.fuchsia.dev/infra/flagutil"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

const simulateLongDesc = `Simulate the impact of adding or removing builders to/from CQ or CI.

Currently simulating changes to trigger-on-upload behavior is not supported.
`

func cmdSimulate(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "simulate -cq-add builder_a -cq-add builder_b -ci-remove builder_c",
		ShortDesc: "Simulate builder configuration changes.",
		LongDesc:  simulateLongDesc,
		CommandRun: func() subcommands.CommandRun {
			c := &simulateCmd{}
			c.Init(authOpts)
			return c
		},
	}
}

type simulateCmd struct {
	commonFlags

	cqAdd    flagutil.RepeatedStringValue
	cqRemove flagutil.RepeatedStringValue
	ciAdd    flagutil.RepeatedStringValue
	ciRemove flagutil.RepeatedStringValue
}

func (c *simulateCmd) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
	c.Flags.Var(&c.cqAdd, "cq-add", "Builder to be added to presubmit, multiple instances of this flag are allowed")
	c.Flags.Var(&c.cqRemove, "cq-remove", "Builder to be removed from presubmit, multiple instances of this flag are allowed")
	c.Flags.Var(&c.ciAdd, "ci-add", "Builder to be added to CI, multiple instances of this flag are allowed")
	c.Flags.Var(&c.ciRemove, "ci-remove", "Builder to be removed from CI, multiple instances of this flag are allowed")
}

func (c *simulateCmd) parseArgs() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	return nil
}

func (c *simulateCmd) Run(a subcommands.Application, _ []string, _ subcommands.Env) int {
	if err := c.parseArgs(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}

	if err := c.main(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *simulateCmd) main() error {
	ctx := context.Background()

	authenticator := auth.NewAuthenticator(ctx, auth.OptionalLogin, c.parsedAuthOpts)
	tokenSource, err := authenticator.TokenSource()
	if err != nil {
		if err == auth.ErrLoginRequired {
			fmt.Fprintf(os.Stderr, "You need to login first by running:\n")
			fmt.Fprintf(os.Stderr, "  luci-auth login -scopes %q\n", strings.Join(c.parsedAuthOpts.Scopes, " "))
		}
		return err
	}

	if c.quiet {
		log.SetOutput(ioutil.Discard)
	}

	client, err := bigquery.NewClient(ctx, "fuchsia-infra", option.WithTokenSource(tokenSource))
	if err != nil {
		return err
	}

	return c.runSimulation(ctx, client)
}

// Query strings are defined in queries.go for ease of readability
func (c *simulateCmd) runSimulation(ctx context.Context, client *bigquery.Client) error {
	pst, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return err
	}

	// The last two weeks
	periodOfInterestDuration := 14 * 24 * time.Hour

	endTime := time.Now().In(pst).Truncate(24 * time.Hour)
	startTime := endTime.Add(-periodOfInterestDuration)
	startTimeString := startTime.Format("2006-01-02 15:04:05+00")
	endTimeString := endTime.Format("2006-01-02 15:04:05+00")
	log.Printf("     Period of interest: %s - %s", startTimeString, endTimeString)

	log.Print("Fetching average subtask runtime...")
	var avgTaskRuntimeResult []AvgTaskDuration
	if err := runQuery(ctx, client, fmt.Sprintf(avgTaskRuntimeQuery, startTimeString, endTimeString), &avgTaskRuntimeResult); err != nil {
		return err
	}
	if len(avgTaskRuntimeResult) == 0 {
		return errors.New("no results for avgTaskRuntimeQuery")
	}
	avgTaskRuntime := avgTaskRuntimeResult[0].AvgDuration

	log.Print("Fetching device counts...")
	var deviceCounts []DeviceCount
	if err := runQuery(ctx, client, fmt.Sprintf(botCountQuery, startTimeString, endTimeString), &deviceCounts); err != nil {
		return err
	}

	availableBots := map[string]int{}
	for _, dc := range deviceCounts {
		availableBots[dc.DeviceType] = dc.BotCount
	}
	// Arbitrarily large number of GCE hosts, since we can scale these up
	availableBots["gce"] = math.MaxInt32

	log.Print("Fetching testing task runs during period of interest...")
	testingTaskRunsQuery := fmt.Sprintf(testingTasksQuery, startTimeString, endTimeString, startTimeString, endTimeString)

	var testingTaskRuns []TestingTask
	if err := runQuery(ctx, client, testingTaskRunsQuery, &testingTaskRuns); err != nil {
		return err
	}
	sort.SliceStable(testingTaskRuns, func(i, j int) bool {
		if testingTaskRuns[i].CreateTime != testingTaskRuns[j].CreateTime {
			return testingTaskRuns[i].CreateTime.Before(testingTaskRuns[j].CreateTime)
		} else {
			return testingTaskRuns[i].Duration < testingTaskRuns[j].Duration
		}
	})

	taskCountPerBuilder := map[string]int{}

	for _, run := range testingTaskRuns {
		if run.Duration == 0 {
			run.Duration = avgTaskRuntime
		}
		taskCountPerBuilder[run.Builder] += 1
	}
	log.Printf("     %d rows found", len(testingTaskRuns))

	if c.verbose {
		fmt.Println("Tasks:")
		for builder, count := range taskCountPerBuilder {
			fmt.Println("Task Count: ", builder, " | ", count)
		}
		fmt.Println("Bots:")
		for dt, count := range deviceCounts {
			fmt.Println("Bot Count: ", dt, " | ", count)
		}
	}

	if len(c.cqAdd)+len(c.ciAdd) > 0 {
		log.Print("Fetching statistics on proposed builder additions...")
		// TODO: Fetch worker footprint for added builders
	}

	log.Print("Running Simulation to gather baseline information...")
	result := c.simulate(startTime, endTime, availableBots, testingTaskRuns, true)
	baselineWaitingTimes := result.waitingTimes
	baselineRuntimes := result.runtimes
	stepResultsBaseline := result.stepResults

	log.Print("Running Simulation with proposed changes...")
	result = c.simulate(startTime, endTime, availableBots, testingTaskRuns, false)
	proposedWaitingTimes := result.waitingTimes
	proposedRuntimes := result.runtimes
	stepResultsProposed := result.stepResults
	log.Print("Simulation Complete!")

	historicalPending := map[string]time.Duration{}
	for _, testingTask := range testingTaskRuns {
		historicalPending[testingTask.DeviceType] += testingTask.PendingDuration
	}

	if c.verbose {
		reportSimulationDifferences(availableBots, stepResultsBaseline, stepResultsProposed)
	}

	fmt.Println("\nDifference in hardware pending times (in minutes):")
	if c.verbose {
		fmt.Println("device type | delta | baseline | proposed | historical")
	} else {
		fmt.Println("device type | delta | baseline | proposed")
	}

	var dts []string
	for k := range availableBots {
		dts = append(dts, k)
	}
	sort.Strings(dts)

	maxLen := maxLength(availableBots)
	for _, dt := range dts {
		buffer := strings.Repeat(" ", maxLen-len(dt))
		if c.verbose {
			fmt.Printf(
				"%s%s | %f | %f | %f | %f\n",
				dt,
				buffer,
				(proposedWaitingTimes[dt] - baselineWaitingTimes[dt]).Minutes(),
				baselineWaitingTimes[dt].Minutes(),
				proposedWaitingTimes[dt].Minutes(),
				historicalPending[dt].Minutes())
		} else {
			fmt.Printf(
				"%s%s | %f | %f | %f\n",
				dt,
				buffer,
				(proposedWaitingTimes[dt] - baselineWaitingTimes[dt]).Minutes(),
				baselineWaitingTimes[dt].Minutes(),
				proposedWaitingTimes[dt].Minutes())
		}
	}

	fmt.Println("\nDifference in device total runtimes (in hours):")
	fmt.Println("device type | delta | baseline | proposed")

	for _, dt := range dts {
		buffer := strings.Repeat(" ", maxLen-len(dt))
		fmt.Printf(
			"%s%s | %f | %f | %f\n",
			dt,
			buffer,
			(proposedRuntimes[dt] - baselineRuntimes[dt]).Hours(),
			baselineRuntimes[dt].Hours(),
			proposedRuntimes[dt].Hours())
	}

	return nil
}

type SimulateResults struct {
	waitingTimes map[string]time.Duration
	runtimes     map[string]time.Duration
	stepResults  []StepStatus
}

type RecoveringBot struct {
	DeviceType   string
	RecoveryTime time.Time
}

func (c *simulateCmd) simulate(
	startTime time.Time,
	endTime time.Time,
	originalIdleBots map[string]int,
	taskRuns []TestingTask,
	baseline bool,
) SimulateResults {

	const timestepIncrement = 5 * time.Second
	var runningTasks, waitingTasks []TestingTask
	waitingTimes := map[string]time.Duration{}
	runtimes := map[string]time.Duration{}
	recoveringBots := []RecoveringBot{}
	var stepResults []StepStatus
	idleBots := map[string]int{}
	for k, v := range originalIdleBots {
		idleBots[k] = v
	}

	var cqRemove, ciRemove, cqAdd, ciAdd []string
	if !baseline {
		cqRemove = c.cqRemove
		ciRemove = c.ciRemove
		ciAdd = c.ciAdd
		cqAdd = c.cqAdd
	}

	for currTime := startTime; currTime.Before(endTime); currTime = currTime.Add(timestepIncrement) {
		recoveringBotSliceIndex := len(recoveringBots)
		for idx, bot := range recoveringBots {
			if currTime.After(bot.RecoveryTime) {
				idleBots[bot.DeviceType] += 1
			} else {
				recoveringBotSliceIndex = idx
				break
			}
		}
		recoveringBots = recoveringBots[recoveringBotSliceIndex:]

		var updatedRunningTasks []TestingTask
		for _, task := range runningTasks {
			if currTime.After(task.CreateTime.Add(task.Duration)) {
				if !contains([]string{"gce", "Cavium"}, task.DeviceType) {
					recoveringBots = append(recoveringBots, RecoveringBot{task.DeviceType, currTime.Add(75 * time.Second)})
				} else {
					idleBots[task.DeviceType] += 1
				}
			} else {
				updatedRunningTasks = append(updatedRunningTasks, task)
			}
		}
		runningTasks = updatedRunningTasks

		var updatedWaitingTasks []TestingTask
		for _, task := range waitingTasks {
			if idleBots[task.DeviceType] > 0 {
				idleBots[task.DeviceType] -= 1
				runningTasks = append(runningTasks, task)
			} else {
				updatedWaitingTasks = append(updatedWaitingTasks, task)
			}
		}
		waitingTasks = updatedWaitingTasks

		for len(taskRuns) > 0 && taskRuns[0].CreateTime.Before(currTime) {
			task := taskRuns[0]
			taskRuns = taskRuns[1:]

			if task.IsTry && len(cqRemove) > 0 {
				if contains(cqRemove, task.Builder) {
					continue
				}
			} else if !task.IsTry && len(ciRemove) > 0 {
				if contains(ciRemove, task.Builder) {
					continue
				}
			}

			if idleBots[task.DeviceType] > 0 {
				idleBots[task.DeviceType] -= 1
				runningTasks = append(runningTasks, task)
			} else {
				waitingTasks = append(waitingTasks, task)
			}
		}

		if len(cqAdd)+len(ciAdd) > 0 {
			// TODO: add jobs based on cq/ci footprint
		}

		for _, task := range waitingTasks {
			waitingTimes[task.DeviceType] += timestepIncrement
		}

		for _, task := range runningTasks {
			runtimes[task.DeviceType] += timestepIncrement
		}

		if c.verbose {
			stepResults = append(stepResults, StepStatus{
				currTime,
				runningTasks,
				waitingTasks,
				idleBots,
				taskRuns,
				waitingTimes,
			})
		}
	}
	return SimulateResults{waitingTimes, runtimes, stepResults}
}

func runQuery(ctx context.Context, client *bigquery.Client, query string, ptr interface{}) error {
	q := client.Query(query)
	iter, err := q.Read(ctx)
	if err != nil {
		return err
	}

	var rows []map[string]bigquery.Value
	for {
		row := make(map[string]bigquery.Value)
		err := iter.Next(&row)
		if err == iterator.Done {
			break
		} else if err != nil {
			return err
		}
		rows = append(rows, row)
	}

	// This is a hacky way to easily deserialize rows into objects
	// Copy at your own peril!
	jsonRows, err := json.Marshal(rows)
	if err != nil {
		return err
	}

	return json.Unmarshal(jsonRows, &ptr)
}

func reportSimulationDifferences(deviceTypes map[string]int, baselineSimulation, proposedSimulation []StepStatus) {
	for idx, baselineStep := range baselineSimulation {
		proposedStep := proposedSimulation[idx]
		diffStrings := []string{fmt.Sprintf("Diffs for Execution step %d", idx+1)}

		for dt := range deviceTypes {
			bworkers := baselineStep.idleBots[dt]
			pworkers := proposedStep.idleBots[dt]
			if bworkers != pworkers {
				s := fmt.Sprintf("Diff available workers: %s %d | %d", dt, bworkers, pworkers)
				diffStrings = append(diffStrings, s)
			}
			bpending := baselineStep.waitingTimes[dt]
			ppending := proposedStep.waitingTimes[dt]
			if bpending != ppending {
				s := fmt.Sprintf("Diff in pending minutes: %s %f | %f", dt, bpending.Minutes(), ppending.Minutes())
				diffStrings = append(diffStrings, s)
			}
		}

		if len(baselineStep.runningTasks) != len(proposedStep.runningTasks) {
			s := fmt.Sprintf("Diff runningTasks length: %d | %d", len(baselineStep.runningTasks), len(proposedStep.runningTasks))
			diffStrings = append(diffStrings, s)
		}
		if len(baselineStep.waitingTasks) != len(proposedStep.waitingTasks) {
			s := fmt.Sprintf("Diff waitingTasks length: %d | %d", len(baselineStep.waitingTasks), len(proposedStep.waitingTasks))
			diffStrings = append(diffStrings, s)
		}
		if len(baselineStep.taskRuns) != len(proposedStep.taskRuns) {
			s := fmt.Sprintf("Diff scheduledRuns length: %d | %d", len(baselineStep.taskRuns), len(proposedStep.taskRuns))
			diffStrings = append(diffStrings, s)
		}

		if len(diffStrings) > 1 {
			for _, str := range diffStrings {
				log.Print(str)
			}
			log.Print("\n")
		}
	}
}

func contains(s []string, str string) bool {
	for _, v := range s {
		if v == str {
			return true
		}
	}

	return false
}

func maxLength(s map[string]int) int {
	max := 0
	for str := range s {
		if len(str) > max {
			max = len(str)
		}
	}
	return max
}
