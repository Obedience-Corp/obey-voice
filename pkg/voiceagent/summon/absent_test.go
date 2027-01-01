package summon

import "testing"

func TestAbsentIdentityLeavesItsNameToWhoeverIsPresent(t *testing.T) {
	r, err := NewRoster([]Identity{
		{ID: "obey", DisplayName: "Obey"},
		{ID: "milo-stage", DisplayName: "Milo Stage", Aliases: []string{"Obey"}, Absent: true},
		{ID: "milo", DisplayName: "Milo"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for input, want := range map[string]string{"Obey, hello": "obey", "Milo, hello": "milo", "@milo hello": "milo"} {
		if got := r.ResolveForegroundControl(input); got.Kind != ExactControlValid || got.Address.PersonaID != want {
			t.Errorf("%q = %+v", input, got)
		}
	}
	if _, absent := r.AbsentName("Milo"); absent {
		t.Error("a name somebody present goes by is reported absent")
	}
	if name, absent := r.AbsentName("milo-stage"); !absent || name != "Milo Stage" {
		t.Errorf("AbsentName = %q, %v", name, absent)
	}
	if got := r.ResolveForegroundControl("@milo-stage hello"); got.Kind != ExactControlInvalid {
		t.Errorf("mention of an absent persona = %+v", got)
	}
	if got := r.ResolveForegroundControl("switch to the other window"); got.Kind != ExactControlNone {
		t.Errorf("ordinary text = %+v", got)
	}
}
