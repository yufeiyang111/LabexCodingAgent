package sync

// LifecycleObserverFunc 将已有函数适配为 observer，不增加第二套事件源。
type LifecycleObserverFunc func(LifecycleEvent)

func (f LifecycleObserverFunc) OnSyncEvent(event LifecycleEvent) { f(event) }

// LifecycleObservers 只分发同一 Client 的事件；它不改变事件内容或执行逻辑。
type LifecycleObservers []LifecycleObserver

func (observers LifecycleObservers) OnSyncEvent(event LifecycleEvent) {
	for _, observer := range observers {
		if observer != nil {
			observer.OnSyncEvent(event)
		}
	}
}
