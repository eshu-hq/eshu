package demo;

// Negative: public class FakeLineComment { void noop() {} }
/* Negative:
interface FakeBlockInterface {
    void fakeMethod();
}
*/

public interface Executor {
    int run(int value);
}

enum Mode {
    FAST,
    SAFE
}

@Service
public class TaskRunner implements Executor {
    private static final String FAKE_CODE = "public void fakeStringMethod() {}";
    private final Mode currentMode = Mode.FAST;

    public TaskRunner() {
    }

    @Override
    public int run(
        int value
    ) {
        return computeHelper(value);
    }

    private int computeHelper(int input) {
        return input + 1;
    }

    @Test
    public void verifyRun() {
        run(1);
    }
}

class SecondaryRunner {
    public int run(int x) {
        return x;
    }
}
