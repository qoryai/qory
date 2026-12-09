package cmd

import (
	"time"

	"github.com/qoryai/qory/internal/machinestep"
)

// machineStepsFileFlag is the hidden flag of qory run that sets the path of the file
// that the machine's start script writes: the steps of the start of the machine the run
// runs on.
const machineStepsFileFlag = "machine-steps-file"

// machineStepsFileUsage is the help of --machine-steps-file, which --help does not show.
const machineStepsFileUsage = "with --run-code-file, write the steps of the machine's start, one JSON object per line in <file>, as the run's machine step"

// textMachineOnlyWithCode is the error of --machine-steps-file without --run-code-file.
const textMachineOnlyWithCode = "remove --" + machineStepsFileFlag + ": it applies only with --" + runCodeFileFlag

// writeMachineStep writes the machine step of run from the file at path, as
// [machinestep.Write] does, with each of its lines through said. The caller writes it
// before any other step of the run: only the run's first step may start before the open.
func writeMachineStep(run openedRun, path string, said func(string)) {
	machinestep.Write(machineRun{run}, path, said)
}

// machineRun is an [openedRun] as a [machinestep.Run].
type machineRun struct{ run openedRun }

// StartStep is [openedRun.StartStep]; its step's ExitAt ends it at the time of the call.
func (m machineRun) StartStep(kind, name string) (machinestep.Step, error) {
	s, err := m.run.StartStep(kind, name)
	if err != nil {
		return nil, err
	}
	return nowStep{s}, nil
}

// StartStepAt is [openedRun.StartStepAt].
func (m machineRun) StartStepAt(kind, name string, at time.Time) (machinestep.Step, error) {
	s, err := m.run.StartStepAt(kind, name, at)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// nowStep is a [hostStep] whose ExitAt is its Exit, at the time of the call.
type nowStep struct{ hostStep }

// ExitAt is Exit: at is not used.
func (s nowStep) ExitAt(state string, exitCode int, _ time.Time) error {
	return s.Exit(state, exitCode)
}
