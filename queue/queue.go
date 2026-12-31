package queue

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
)

type Node struct {
	Item interface{}
	Next *Node
}

type Queue struct {
	sync.Mutex
	Count    int32
	Capacity int32
	Head     *Node
	Last     *Node
}

func NewQueue() *Queue {
	node := &Node{}
	return &Queue{
		Count:    0,
		Capacity: math.MaxInt32,
		Head:     node,
		Last:     node,
	}
}

func (q *Queue) Put(item interface{}) error {
	if item == nil {
		return errors.New("item can't be nil")
	}

	q.Lock()
	defer q.Unlock()
	if atomic.LoadInt32(&q.Count) >= q.Capacity {
		return errors.New("queue size exceeding maximum capacity")
	}
	node := &Node{Item: item}
	q.Last.Next = node
	q.Last = node
	atomic.AddInt32(&q.Count, 1)
	return nil
}

func (q *Queue) Poll() (has bool, item interface{}) {
	q.Lock()
	defer q.Unlock()
	node := q.Head.Next
	if node == nil {
		return false, nil
	}
	res := node.Item
	node.Item = nil // help GC
	q.Head = node
	atomic.AddInt32(&q.Count, -1)
	return true, res
}

// Clear removes all queued items.
func (q *Queue) Clear() {
	q.Lock()
	defer q.Unlock()
	node := &Node{}
	q.Head = node
	q.Last = node
	atomic.StoreInt32(&q.Count, 0)
}

// Drain removes and returns all queued items in FIFO order.
func (q *Queue) Drain() []interface{} {
	q.Lock()
	defer q.Unlock()
	items := make([]interface{}, 0, atomic.LoadInt32(&q.Count))
	for q.Head.Next != nil {
		node := q.Head.Next
		items = append(items, node.Item)
		node.Item = nil
		q.Head = node
	}
	q.Last = q.Head
	atomic.StoreInt32(&q.Count, 0)
	return items
}

func (q *Queue) HasNext() bool {
	return atomic.LoadInt32(&q.Count) > 0
}
