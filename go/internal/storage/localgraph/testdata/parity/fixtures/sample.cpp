// Negative: int fake_cpp_comment() { return 0; }
/* Negative:
class FakeBlockCpp {
public:
    void fakeMethod() {}
};
*/

static const char *FAKE_RAW = R"(class FakeRawCpp {}; int fake_raw_fn() { return 1; })";

struct Metric {
    int count;
};

enum State {
    STATE_INIT,
    STATE_DONE
};

using CounterId = int;

class BaseCalc {
public:
    virtual int compute(int x) {
        return x;
    }
};

class FastCalc : public BaseCalc {
public:
    int compute(
        int x
    ) {
        return internalStep(x);
    }

    int outOfLine(int y);

private:
    int internalStep(int v) {
        return v + 1;
    }
};

int FastCalc::outOfLine(int y) {
    return y * 2;
}

int top_level_compute(
    int a,
    CounterId b
) {
    return a + b;
}
