// Negative: pub fn fake_line_comment() {}
/* Negative:
pub struct FakeBlockStruct {}
pub fn fake_block_fn() {}
*/

const FAKE_RAW_STR: &str = r#"pub fn fake_raw_fn() {} struct FakeRawStruct {}"#;

pub trait Runnable {
    fn run(&self) -> usize;
}

pub type WorkerId = u64;

pub enum Status {
    Idle,
    Active,
}

#[derive(Debug)]
pub struct Engine<T> {
    pub value: T,
}

pub fn compute_metric<T: Copy>(
    input: T,
    scale: usize,
) -> usize {
    fn inner_step(n: usize) -> usize {
        n + 1
    }
    let _annotated: Option<WorkerId> = None;
    let _ = input;
    inner_step(scale)
}

fn private_helper(v: usize) -> usize {
    v * 2
}

impl<T> Engine<T> {
    pub fn compute_metric(&self, n: usize) -> usize {
        private_helper(n)
    }

    fn internal_tick(&self) -> usize {
        1
    }
}

#[test]
fn test_engine_metric() {
    let _ = compute_metric(1, 2);
}
