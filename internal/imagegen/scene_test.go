package imagegen

import "testing"

func TestParseSceneFenced(t *testing.T) {
	sc, err := ParseScene("```json\n" + `{"background":"market","shot":"wide","characters":[{"name":"Mira","appearance":"silver hair","position":"left"},{"name":"Skip","appearance":" "}]}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	if sc.Background != "market" || sc.Shot != "wide" || len(sc.Characters) != 1 || sc.Characters[0] != (Character{Name: "Mira", Appearance: "silver hair", Position: "left"}) {
		t.Fatalf("unexpected scene: %+v", sc)
	}
}

func TestParseSceneBadPositionBecomesCenter(t *testing.T) {
	sc, err := ParseScene(`{"characters":[{"appearance":"silver hair","position":"up"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Characters) != 1 || sc.Characters[0].Position != "center" {
		t.Fatalf("unexpected characters: %+v", sc.Characters)
	}
}

func TestFlattenSceneOrder(t *testing.T) {
	sc := Scene{Background: "market", Shot: "wide", Characters: []Character{
		{Name: "Mira", Appearance: "silver hair", Clothing: "coat", Action: "pointing", Position: "left"},
		{Name: "Galen", Appearance: "red hair", Action: "running", Position: "right"},
	}}
	want := "market, wide, silver hair, coat, pointing, left, red hair, running, right"
	if got := FlattenScene(sc); got != want {
		t.Fatalf("FlattenScene = %q, want %q", got, want)
	}
}
