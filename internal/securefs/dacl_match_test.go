package securefs

import "testing"

func TestDACLSectionMatches(t *testing.T) {
	const (
		fileDesired = "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)"
		dirDesired  = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;S-1-5-21-123-456-789-1001)"
	)

	tests := []struct {
		name      string
		existing  string
		desired   string
		protected bool
		want      bool
	}{
		{
			name:      "exact D:P file match",
			existing:  fileDesired,
			desired:   fileDesired,
			protected: true,
			want:      true,
		},
		{
			name:      "owner and AI flag on Windows file",
			existing:  "O:S-1-5-21-123-456-789-1001G:D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: true,
			want:      true,
		},
		{
			name:      "owner and AI flag on Windows directory with SACL",
			existing:  "O:S-1-5-21-123-456-789-1001G:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;S-1-5-21-123-456-789-1001)S:AI(AU;SAFA;FA;;;WD)",
			desired:   dirDesired,
			protected: true,
			want:      true,
		},
		{
			name:      "owner SID ending in D before D section",
			existing:  "O:WDD:PAI(A;;FA;;;SY)(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      true,
		},
		{
			name:      "reordered ACEs",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;;FA;;;S-1-5-21-123-456-789-1001)(A;;FA;;;BA)(A;;FA;;;SY)",
			desired:   fileDesired,
			protected: true,
			want:      true,
		},
		{
			name:      "owner is SY with deduplicated ACEs",
			existing:  "O:SYD:PAI(A;;FA;;;SY)(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;SY)",
			protected: true,
			want:      true,
		},
		{
			name:      "owner is S-1-5-18 raw SID alias for SY",
			existing:  "O:SYD:PAI(A;;FA;;;BA)(A;;FA;;;SY)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-18)",
			protected: true,
			want:      true,
		},
		{
			name:      "owner is BA with duplicate ACE in existing",
			existing:  "O:BAD:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      true,
		},
		{
			name:      "owner is S-1-5-32-544 raw SID alias for BA",
			existing:  "O:BAD:PAI(A;;FA;;;SY)(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-32-544)",
			protected: true,
			want:      true,
		},
		{
			name:      "duplicate SY missing distinct owner ACE must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;SY)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "extra ACE must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)(A;;FR;;;WD)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "missing ACE must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;;FA;;;SY)(A;;FA;;;BA)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "unprotected D:(...) must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "unprotected D:AI(...) must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:AI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "control SE_DACL_PROTECTED false must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: false,
			want:      false,
		},
		{
			name:      "unexpected AR flag must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAR(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "unexpected partial A flag must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PA(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "unexpected NO_ACCESS_CONTROL must not match",
			existing:  "O:BAD:NO_ACCESS_CONTROL",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "inherited ID ACE on directory must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;OICIID;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   dirDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "inherited ID ACE on file must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;ID;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "directory inherit flags missing on existing must not match",
			existing:  "O:S-1-5-21-123-456-789-1001D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-123-456-789-1001)",
			desired:   dirDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "deny ACE must not match allow ACE",
			existing:  "O:BAD:PAI(D;;FA;;;SY)(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      false,
		},
		{
			name:      "missing D section fails safe",
			existing:  "O:BAG:BA",
			desired:   fileDesired,
			protected: true,
			want:      false,
		},
		{
			name:      "duplicate D section fails safe",
			existing:  "D:P(A;;FA;;;SY)D:P(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      false,
		},
		{
			name:      "empty DACL fails safe",
			existing:  "D:P",
			desired:   "D:P",
			protected: true,
			want:      false,
		},
		{
			name:      "unbalanced parens fail safe",
			existing:  "D:PAI(A;;FA;;;SY)(A;;FA;;;BA",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      false,
		},
		{
			name:      "trailing text between ACEs fails safe",
			existing:  "D:PAI(A;;FA;;;SY)junk(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      false,
		},
		{
			name:      "conditional ACE fails safe",
			existing:  "D:PAI(XA;;FA;;;SY;(Member_of {SID(BA)}))(A;;FA;;;BA)",
			desired:   "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
			protected: true,
			want:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := daclSectionMatches(tc.existing, tc.desired, tc.protected); got != tc.want {
				t.Fatalf("daclSectionMatches(%q, %q, %v) = %v, want %v", tc.existing, tc.desired, tc.protected, got, tc.want)
			}
		})
	}
}
