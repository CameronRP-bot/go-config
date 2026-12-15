package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestThermalMotionForComms(t *testing.T) {
	for _, test := range []struct {
		enable                bool
		out                   string
		runClassifier, postPr bool
	}{
		{false, "at-esl", false, false},
		{false, "uart", false, false},
		{true, "uart", true, false},
		{true, "simple", true, false},
		{true, "at-esl", true, true},
	} {
		run, post := ThermalMotionForComms(test.enable, test.out)
		assert.Equal(t, test.runClassifier, run, "%v %s run-classifier", test.enable, test.out)
		assert.Equal(t, test.postPr, post, "%v %s postprocess", test.enable, test.out)
	}
}

func TestNeedsMediumPower(t *testing.T) {
	assert.False(t, NeedsMediumPower(false, "uart"))
	assert.True(t, NeedsMediumPower(true, "uart"))
	assert.False(t, NeedsMediumPower(true, "at-esl"))
}
