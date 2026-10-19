package builder

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/cron"
	"github.com/appit-platform/appit/pkg/models"
)

// Job limits (D60). The timeout cannot exceed the 15-minute request limit.
const (
	MaxJobs           = 20
	DefaultJobTimeout = time.Minute
	MaxJobTimeout     = 15 * time.Minute
)

var jobName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// PlanJobs validates [[jobs]] from appit.toml.
func PlanJobs(specs []models.JobSpec) ([]models.Job, error) {
	if len(specs) > MaxJobs {
		return nil, fmt.Errorf("%s declares %d jobs; at most %d are allowed", ManifestFile, len(specs), MaxJobs)
	}
	seen := map[string]bool{}
	var jobs []models.Job
	for _, s := range specs {
		if !jobName.MatchString(s.Name) || seen[s.Name] {
			return nil, fmt.Errorf("job name %q must be unique, 1-40 lowercase letters, digits or dashes", s.Name)
		}
		seen[s.Name] = true
		if _, err := cron.Parse(s.Schedule); err != nil {
			return nil, fmt.Errorf("job %s: %w", s.Name, err)
		}
		if !strings.HasPrefix(s.Path, "/") || strings.HasPrefix(s.Path, "//") || strings.ContainsAny(s.Path, " \t\r\n#") || len(s.Path) > 512 {
			return nil, fmt.Errorf("job %s: path %q must be an absolute path such as /jobs/report", s.Name, s.Path)
		}
		timeout := DefaultJobTimeout
		if s.Timeout != "" {
			d, err := time.ParseDuration(s.Timeout)
			if err != nil || d < time.Second || d > MaxJobTimeout {
				return nil, fmt.Errorf("job %s: timeout %q must be between 1s and 15m", s.Name, s.Timeout)
			}
			timeout = d
		}
		jobs = append(jobs, models.Job{Name: s.Name, Schedule: strings.TrimSpace(s.Schedule), Path: s.Path, TimeoutSeconds: int(timeout / time.Second)})
	}
	return jobs, nil
}
