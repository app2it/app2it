package builder

import (
	"errors"
	"fmt"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// Deploy task limits. A task holds a build slot and the project's next
// release, so all of a release's tasks share one short limit.
const (
	MaxTasks          = 5
	DefaultTaskTime   = time.Minute
	MaxDeployTaskTime = 5 * time.Minute
)

// PlanTasks validates [[tasks]] from app2it.toml. A task's name is signed like
// a job's, so the two can't share one.
func PlanTasks(specs []models.TaskSpec, jobs []models.Job) ([]models.Task, error) {
	if len(specs) > MaxTasks {
		return nil, fmt.Errorf("%s declares %d tasks; at most %d are allowed", ManifestFile, len(specs), MaxTasks)
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		seen[j.Name] = true
	}
	var tasks []models.Task
	var total time.Duration
	for _, s := range specs {
		if !jobName.MatchString(s.Name) || seen[s.Name] {
			return nil, fmt.Errorf("task name %q must be 1-40 lowercase letters, digits or dashes, and differ from every other task and job", s.Name)
		}
		seen[s.Name] = true
		if s.Trigger != models.TaskTriggerDeploy {
			return nil, fmt.Errorf(`task %s: trigger must be "deploy"`, s.Name)
		}
		if !validCallPath(s.Path) {
			return nil, fmt.Errorf("task %s: path %q must be an absolute path such as /tasks/migrate", s.Name, s.Path)
		}
		timeout := DefaultTaskTime
		if s.Timeout != "" {
			d, err := time.ParseDuration(s.Timeout)
			if err != nil || d < time.Second || d > MaxDeployTaskTime {
				return nil, fmt.Errorf("task %s: timeout %q must be between 1s and 5m", s.Name, s.Timeout)
			}
			timeout = d
		}
		total += timeout
		tasks = append(tasks, models.Task{Name: s.Name, Trigger: s.Trigger, Path: s.Path, TimeoutSeconds: int(timeout / time.Second)})
	}
	if total > MaxDeployTaskTime {
		return nil, fmt.Errorf("the deploy tasks' timeouts add up to %s; together they may take at most 5m", total)
	}
	return tasks, nil
}

var errStaticTasks = errors.New("a static site can't answer a task's POST; remove [[tasks]] or deploy an app")

// taskTime is how long tasks may take together.
func taskTime(tasks []models.Task) time.Duration {
	var total time.Duration
	for _, t := range tasks {
		total += time.Duration(t.TimeoutSeconds) * time.Second
	}
	return total
}
