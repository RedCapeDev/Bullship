package monitor

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

type Container struct {
	Name          string   `json:"name"`
	Image         string   `json:"image"`
	Ready         bool     `json:"ready"`
	Restarts      int      `json:"restarts"`
	CPURequest    *float64 `json:"cpu_request"`
	CPULimit      *float64 `json:"cpu_limit"`
	MemoryRequest *float64 `json:"memory_request"`
	MemoryLimit   *float64 `json:"memory_limit"`
}

type Pod struct {
	Name       string      `json:"name"`
	Phase      string      `json:"phase"`
	Ready      string      `json:"ready"`
	Restarts   int         `json:"restarts"`
	Node       string      `json:"node"`
	StartedAt  *time.Time  `json:"started_at"`
	Containers []Container `json:"containers"`
	ready      int
}

var decimal = map[string]string{"n": "e-9", "u": "e-6", "m": "e-3", "k": "e3", "M": "e6", "G": "e9", "T": "e12", "P": "e15", "E": "e18"}

var binary = map[string]float64{"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40, "Pi": 1 << 50, "Ei": 1 << 60}

// Kubernetes quantity grammar: signed decimal, then a suffix or a decimal exponent. "1E" is exa, "1E3" is an exponent.
var quantityRe = regexp.MustCompile(`^([+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+))([eE][+-]?[0-9]+|[KMGTPE]i|[numkMGTPE])?$`)

func ParseQuantity(s string) (float64, error) {
	m := quantityRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("quantity %q", s)
	}
	if mult, ok := binary[m[2]]; ok {
		v, err := strconv.ParseFloat(m[1], 64)
		return v * mult, err
	}
	if exp, ok := decimal[m[2]]; ok {
		return strconv.ParseFloat(m[1]+exp, 64)
	}
	return strconv.ParseFloat(s, 64)
}

func quantity(m map[string]string, key string) *float64 {
	v, err := ParseQuantity(m[key])
	if err != nil {
		return nil
	}
	return &v
}

func ParsePods(raw []byte) ([]Pod, error) {
	type resources struct{ Requests, Limits map[string]string }
	var list struct {
		Items []struct {
			Metadata struct{ Name string }
			Spec     struct {
				NodeName   string
				Containers []struct {
					Name, Image string
					Resources   resources
				}
			}
			Status struct {
				Phase             string
				StartTime         *time.Time
				ContainerStatuses []struct {
					Name         string
					Ready        bool
					RestartCount int
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	pods := make([]Pod, 0, len(list.Items))
	for _, it := range list.Items {
		p := Pod{Name: it.Metadata.Name, Phase: it.Status.Phase, Node: it.Spec.NodeName, StartedAt: it.Status.StartTime, Containers: []Container{}}
		for _, sc := range it.Spec.Containers {
			c := Container{
				Name: sc.Name, Image: sc.Image,
				CPURequest: quantity(sc.Resources.Requests, "cpu"), CPULimit: quantity(sc.Resources.Limits, "cpu"),
				MemoryRequest: quantity(sc.Resources.Requests, "memory"), MemoryLimit: quantity(sc.Resources.Limits, "memory"),
			}
			for _, cs := range it.Status.ContainerStatuses {
				if cs.Name == sc.Name {
					c.Ready, c.Restarts = cs.Ready, cs.RestartCount
				}
			}
			if c.Ready {
				p.ready++
			}
			p.Restarts += c.Restarts
			p.Containers = append(p.Containers, c)
		}
		p.Ready = fmt.Sprintf("%d/%d", p.ready, len(p.Containers))
		pods = append(pods, p)
	}
	return pods, nil
}

func Count(pods []Pod) (total, running, notReady int) {
	for _, p := range pods {
		if p.Phase == "Running" {
			running++
		}
		if p.Phase != "Succeeded" && p.ready < len(p.Containers) {
			notReady++
		}
	}
	return len(pods), running, notReady
}
