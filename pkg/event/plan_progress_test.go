package event

import "testing"

func TestPlanProgressOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		completed int
		total     int
		want      PlanProgress
	}{
		{
			name: "empty checklist reports zeros",
			want: PlanProgress{},
		},
		{
			name:      "counters pass through",
			completed: 1,
			total:     2,
			want:      PlanProgress{Done: 1, Total: 2},
		},
		{
			name:      "negative counters clamp to zero",
			completed: -3,
			total:     -1,
			want:      PlanProgress{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := PlanProgressOf(tt.completed, tt.total)
			if got != tt.want {
				t.Fatalf("PlanProgressOf = %+v, want %+v", got, tt.want)
			}
		})
	}
}
