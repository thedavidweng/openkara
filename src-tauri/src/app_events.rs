use std::sync::Arc;

pub trait AppEventSink: Send + Sync {
    fn emit_json(&self, event: &str, payload: serde_json::Value);
}

#[derive(Clone)]
pub struct EventEmitter {
    sink: Arc<dyn AppEventSink>,
}

impl EventEmitter {
    pub fn new(sink: Arc<dyn AppEventSink>) -> Self {
        Self { sink }
    }

    pub fn noop() -> Self {
        Self::new(Arc::new(NoopEventSink))
    }

    pub fn emit(&self, event: &str, payload: impl serde::Serialize) {
        if let Ok(payload) = serde_json::to_value(payload) {
            self.sink.emit_json(event, payload);
        }
    }
}

pub struct NoopEventSink;

impl AppEventSink for NoopEventSink {
    fn emit_json(&self, _event: &str, _payload: serde_json::Value) {}
}
