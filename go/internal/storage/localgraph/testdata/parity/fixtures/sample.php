<?php
// Negative: function fake_line_comment() {}
/* Negative:
class FakeBlockClass {
    public function fakeBlockMethod() {}
}
*/

$fakeString = 'function fake_string_fn() {}';
$fakeNowdoc = <<<'TXT'
class FakeNowdocClass {
    public function noop() {}
}
TXT;

interface Runnable {
    public function run(int $n): int;
}

trait Auditable {
    public function auditTag(): string {
        return "ok";
    }
}

enum Stage {
    case Draft;
    case Live;
}

function compute_total(
    int $base,
    int $tax
): int {
    function inner_round(int $v): int {
        return $v;
    }
    return inner_round($base + $tax);
}

#[Route("/orders")]
class OrderHandler implements Runnable {
    public function run(int $n): int {
        return $this->secretCalc($n);
    }

    public function compute_total(int $n): int {
        return $n;
    }

    private function secretCalc(int $v): int {
        return $v + 1;
    }
}
