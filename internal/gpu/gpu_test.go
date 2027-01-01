package gpu

import "testing"

func TestParseMultiGPUAndMissingSensors(t *testing.T) {
	gpus, err := parse("0, GPU-a, NVIDIA GeForce RTX 4070, 8188, 7900, 3, 41, 12.50, 580.1\n" +
		"1, GPU-b, NVIDIA GeForce RTX 4060, 8188, 8000, [N/A], 38, [N/A], 580.1\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(gpus) != 2 {
		t.Fatalf("got %d GPUs, want 2", len(gpus))
	}
	if gpus[0].Name != "NVIDIA GeForce RTX 4070" || gpus[0].MemTotalMiB != 8188 || gpus[0].PowerW != 12.5 {
		t.Errorf("unexpected first GPU: %+v", gpus[0])
	}
	if gpus[1].UtilPercent != -1 || gpus[1].PowerW != -1 {
		t.Errorf("missing sensors should be -1: %+v", gpus[1])
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := parse("NVIDIA-SMI has failed\n"); err == nil {
		t.Fatal("want an error")
	}
}
