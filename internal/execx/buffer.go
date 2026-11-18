package execx

import "strings"

const (
	defaultHeadLimit = 512 * 1024
	defaultTailLimit = 1024 * 1024
	truncationBanner = "\n...[output truncated]...\n"
)

type headTailBuffer struct {
	headLimit int
	tailLimit int
	head      []byte
	tail      []byte
	tailPos   int
	tailFull  bool
	truncated bool
}

func newHeadTailBuffer(headLimit, tailLimit int) *headTailBuffer {
	if headLimit < 0 {
		headLimit = 0
	}
	if tailLimit < 0 {
		tailLimit = 0
	}
	return &headTailBuffer{
		headLimit: headLimit,
		tailLimit: tailLimit,
	}
}

func (b *headTailBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if total == 0 {
		return 0, nil
	}

	if len(b.head) < b.headLimit {
		need := b.headLimit - len(b.head)
		if len(p) <= need {
			b.head = append(b.head, p...)
			return total, nil
		}
		b.head = append(b.head, p[:need]...)
		p = p[need:]
	}

	if b.tailLimit == 0 {
		b.truncated = true
		return total, nil
	}

	if !b.tailFull && len(b.tail)+len(p) <= b.tailLimit {
		b.tail = append(b.tail, p...)
		if len(b.tail) == b.tailLimit {
			b.tailFull = true
			b.tailPos = 0
		}
		return total, nil
	}

	b.truncated = true
	if len(p) >= b.tailLimit {
		if len(b.tail) != b.tailLimit {
			b.tail = make([]byte, b.tailLimit)
		}
		copy(b.tail, p[len(p)-b.tailLimit:])
		b.tailPos = 0
		b.tailFull = true
		return total, nil
	}

	if !b.tailFull {
		ring := make([]byte, b.tailLimit)
		keep := b.tailLimit - len(p)
		copy(ring, b.tail[len(b.tail)-keep:])
		copy(ring[keep:], p)
		b.tail = ring
		b.tailPos = 0
		b.tailFull = true
		return total, nil
	}
	for _, c := range p {
		b.tail[b.tailPos] = c
		b.tailPos = (b.tailPos + 1) % b.tailLimit
	}
	return total, nil
}

func (b *headTailBuffer) String() string {
	var builder strings.Builder
	builder.Grow(len(b.head) + len(b.tail) + len(truncationBanner))
	builder.Write(b.head)
	if b.truncated {
		builder.WriteString(truncationBanner)
	}
	if b.tailFull && len(b.tail) > 0 {
		builder.Write(b.tail[b.tailPos:])
		builder.Write(b.tail[:b.tailPos])
	} else {
		builder.Write(b.tail)
	}
	return builder.String()
}
