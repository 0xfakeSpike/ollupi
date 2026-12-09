package rsi

import (
	"fmt"
	"io"
	"strings"
)

// Report writes the whole picture: how turns were judged, what tasks and
// lessons exist, and how many replays were recorded. The corrected rate is the
// main number; it is computed over the turns that had a judgement, because an
// unread turn is not an accepted one.
func Report(w io.Writer, s *Store) error {
	counts, err := s.Counts()
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "outcomes:")
	for _, label := range Labels {
		fmt.Fprintf(w, "  %-10s %d\n", label, counts[label])
	}
	judged := counts[Accepted] + counts[Corrected] + counts[Failed]
	if judged > 0 {
		fmt.Fprintf(w, "  %-10s %.0f%% of %d judged\n", "corrected", 100*float64(counts[Corrected])/float64(judged), judged)
	}

	lessons, err := s.LessonCounts()
	if err != nil {
		return err
	}
	applied, err := s.LessonApplied()
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "lessons:")
	for _, status := range LessonStatuses {
		fmt.Fprintf(w, "  %-10s %d\n", status, lessons[status])
	}
	fmt.Fprintf(w, "  %-10s %d\n", "applied", applied)

	tasks, err := s.TaskCounts()
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "tasks:")
	for _, status := range TaskStatuses {
		fmt.Fprintf(w, "  %-10s %d\n", status, tasks[status])
	}
	total, checked, err := s.RunCounts()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "replays: %d recorded, %d judged\n", total, checked)

	outcomes, err := s.Outcomes(20)
	if err != nil {
		return err
	}
	if len(outcomes) == 0 {
		return nil
	}
	fmt.Fprintln(w, "\nrecent:")
	for _, o := range outcomes {
		paths := ""
		if len(o.Evidence.Paths) > 0 {
			paths = "  " + strings.Join(o.Evidence.Paths, ",")
		}
		fmt.Fprintf(w, "  %-10s %.1f  %s  %s%s\n", o.Label, o.Confidence, o.Turn, o.Evidence.MessageClass, paths)
	}
	return nil
}
