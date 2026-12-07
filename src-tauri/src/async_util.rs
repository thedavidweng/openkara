use std::future::Future;
use std::sync::OnceLock;

fn tokio_runtime() -> &'static tokio::runtime::Runtime {
    static RUNTIME: OnceLock<tokio::runtime::Runtime> = OnceLock::new();
    RUNTIME.get_or_init(|| {
        tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
            .expect("source runtime should build")
    })
}

pub(crate) fn block_on_tokio<F>(future: F) -> F::Output
where
    F: Future + Send,
    F::Output: Send,
{
    if let Ok(handle) = tokio::runtime::Handle::try_current() {
        if handle.runtime_flavor() == tokio::runtime::RuntimeFlavor::MultiThread {
            return tokio::task::block_in_place(|| handle.block_on(future));
        }
        return std::thread::scope(|scope| {
            scope
                .spawn(|| tokio_runtime().block_on(future))
                .join()
                .expect("source runtime thread should not panic")
        });
    }
    tokio_runtime().block_on(future)
}

#[cfg(test)]
mod tests {
    use super::block_on_tokio;

    #[test]
    fn runs_outside_a_runtime() {
        assert_eq!(block_on_tokio(async { 1 }), 1);
    }

    #[tokio::test]
    async fn runs_inside_a_current_thread_runtime() {
        assert_eq!(block_on_tokio(async { 2 }), 2);
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 1)]
    async fn runs_inside_a_multi_thread_runtime() {
        assert_eq!(block_on_tokio(async { 3 }), 3);
    }
}
