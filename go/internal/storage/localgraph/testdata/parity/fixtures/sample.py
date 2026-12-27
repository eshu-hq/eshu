# Negative: def fake_comment_fn(): pass
"""
Negative docstring:
class FakeDocstringClass:
    def fake_doc_method(self):
        pass
"""

FAKE_RAW = r"def fake_raw_string(): return 1"
annotated_var: list[dict[str, int]] = []


def compute_score(
    values: list[int],
    weight: float = 1.0,
) -> float:
    def inner_clamp(val: float) -> float:
        return max(0.0, val)

    return inner_clamp(sum(values) * weight)


def _private_helper(x: int) -> int:
    return x + 1


def test_compute_score() -> None:
    assert compute_score([1, 2]) > 0


class BaseModel:
    pass


@dataclass
class Scorer(BaseModel):
    @staticmethod
    def compute_score(raw: int) -> int:
        return _private_helper(raw)

    def _internal_reset(self) -> None:
        return None
