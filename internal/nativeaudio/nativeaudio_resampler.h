#ifndef LM_NATIVEAUDIO_RESAMPLER_H
#define LM_NATIVEAUDIO_RESAMPLER_H

#include <math.h>

#define LM_TAP_TAPS 17

static inline double lm_tap_sinc(double value)
{
    if (fabs(value) < 1e-9) return 1.0;
    const double pi = 3.14159265358979323846;
    double angle = pi * value;
    return sin(angle) / angle;
}

// Interpolate one sample from a complete input window. step is input/output
// sample rate; the caller retains the window across callback boundaries.
static inline float lm_tap_resample_sample(const float* input, double position, double step)
{
    const double pi = 3.14159265358979323846;
    // Downsampling needs a LOW-pass cutoff in input-sample units. Multiplying
    // distance by step instead aliases the kernel: at step ~= 3 its weight sum
    // becomes negative for a third of fractional phases, causing silent gaps.
    double cutoff = 0.98 / fmax(1.0, step);
    int first = (int)floor(position) - LM_TAP_TAPS / 2 + 1;
    double total = 0;
    double mixed = 0;
    for (int tap = 0; tap < LM_TAP_TAPS; tap++) {
        double distance = (first + tap) - position;
        double t = (double)tap / (double)(LM_TAP_TAPS - 1);
        double window = 0.42 - 0.5 * cos(2.0 * pi * t) + 0.08 * cos(4.0 * pi * t);
        double weight = lm_tap_sinc(distance * cutoff) * window;
        total += weight;
        mixed += input[first + tap] * weight;
    }
    // Normalize DC gain for every fractional phase. A defensive fallback keeps
    // an ill-conditioned window from turning real audio into fabricated silence.
    if (fabs(total) <= 1e-9) return input[(int)floor(position + 0.5)];
    return (float)(mixed / total);
}

#endif
