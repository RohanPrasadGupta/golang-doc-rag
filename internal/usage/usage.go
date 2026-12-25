package usage

import "unicode/utf8"

type Counts struct {
	Sent     int `json:"Sent"`
	Received int `json:"Received"`
}

func (c Counts) Add(other Counts) Counts {
	return Counts{
		Sent:     c.Sent + other.Sent,
		Received: c.Received + other.Received,
	}
}

func Estimate(text string) int {
	n := utf8.RuneCountInString(text)
	if n <= 0 {
		return 0
	}
	return (n + 3) / 4
}

func Fill(counts Counts, prompt, reply string) Counts {
	if counts.Sent <= 0 {
		counts.Sent = Estimate(prompt)
	}
	if counts.Received <= 0 {
		counts.Received = Estimate(reply)
	}
	return counts
}
