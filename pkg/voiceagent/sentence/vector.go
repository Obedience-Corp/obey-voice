package sentence

import "math"

// mean averages rows of size numbers and scales the result to length 1.
func mean(data []float32, size int) []float32 {
	out := make([]float32, size)
	for i, v := range data {
		out[i%size] += v
	}
	var sum float64
	for _, v := range out {
		sum += float64(v) * float64(v)
	}
	if sum == 0 {
		return out
	}
	scale := float32(1 / math.Sqrt(sum))
	for i := range out {
		out[i] *= scale
	}
	return out
}
