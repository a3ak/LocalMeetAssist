#include "nativeaudio_resampler.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static const double pi = 3.14159265358979323846;
static const int output_frames = 16000;
static const double steps[] = {
    // Reproduce the ~50 ms zero windows every ~150 ms in the damaged meeting.
    // Both signs matter: host-timestamp rate estimates drift around 48 kHz.
    3.0 + 1.0 / 2405.0,
    3.0 - 1.0 / 2405.0,
    48000.0 / 16000.0,
    44100.0 / 16000.0,
};

static float* make_input(double step, size_t* count)
{
    *count = (size_t)ceil(output_frames * step) + LM_TAP_TAPS * 2;
    float* input = (float*)malloc(*count * sizeof(float));
    if (input == NULL) {
        fprintf(stderr, "cannot allocate test input\n");
        exit(1);
    }
    return input;
}

static int test_constant(void)
{
    const float levels[] = {0.25f, -0.25f, 0.0f};
    for (size_t rate = 0; rate < sizeof(steps) / sizeof(steps[0]); rate++) {
        double step = steps[rate];
        size_t count;
        float* input = make_input(step, &count);
        for (size_t level = 0; level < sizeof(levels) / sizeof(levels[0]); level++) {
            for (size_t i = 0; i < count; i++) input[i] = levels[level];
            double position = LM_TAP_TAPS / 2;
            for (int frame = 0; frame < output_frames; frame++, position += step) {
                float actual = lm_tap_resample_sample(input, position, step);
                if (!isfinite(actual) || fabs(actual - levels[level]) > 1e-6) {
                    fprintf(stderr, "DC/dropout: step=%.12f frame=%d input=%.3f output=%.9f\n",
                        step, frame, levels[level], actual);
                    free(input);
                    return 1;
                }
            }
        }
        free(input);
    }
    return 0;
}

static int test_tone(int stopband)
{
    const double frequency = stopband ? 12000.0 : 1000.0;
    const double amplitude = 0.5;
    for (size_t rate = 0; rate < sizeof(steps) / sizeof(steps[0]); rate++) {
        double step = steps[rate];
        double input_rate = 16000.0 * step;
        size_t count;
        float* input = make_input(step, &count);
        for (size_t i = 0; i < count; i++) {
            input[i] = (float)(amplitude * sin(2.0 * pi * frequency * i / input_rate));
        }
        double position = LM_TAP_TAPS / 2;
        double energy = 0;
        double max_error = 0;
        for (int frame = 0; frame < output_frames; frame++, position += step) {
            float actual = lm_tap_resample_sample(input, position, step);
            double expected = amplitude * sin(2.0 * pi * frequency * position / input_rate);
            if (!isfinite(actual)) {
                fprintf(stderr, "non-finite tone output at step=%.12f frame=%d\n", step, frame);
                free(input);
                return 1;
            }
            energy += actual * (double)actual;
            max_error = fmax(max_error, fabs(actual - expected));
        }
        free(input);
        // Protect against aliasing as well as the zero-window gate: merely
        // accepting a negative weight sum would fix DC but not the filter.
        double rms = sqrt(energy / output_frames);
        if ((!stopband && max_error > 0.02) || (stopband && rms > 0.05)) {
            fprintf(stderr, "%s: step=%.12f rms=%.9f max_error=%.9f\n",
                stopband ? "stopband" : "passband", step, rms, max_error);
            return 1;
        }
    }
    return 0;
}

int main(int argc, char** argv)
{
    if (argc != 2) return 2;
    if (strcmp(argv[1], "constant") == 0) return test_constant();
    if (strcmp(argv[1], "passband") == 0) return test_tone(0);
    if (strcmp(argv[1], "stopband") == 0) return test_tone(1);
    return 2;
}
