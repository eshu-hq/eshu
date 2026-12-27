// Negative: int fake_line_comment(void) { return 0; }
/* Negative:
struct FakeBlockStruct { int x; };
int fake_block_fn(void) { return 1; }
*/

static const char *FAKE_STR = "int fake_string_fn(void) { return 2; }";

struct Point {
    int x;
    int y;
};

enum Color {
    COLOR_RED,
    COLOR_BLUE
};

union Payload {
    int i;
    float f;
};

typedef int MetricId;

static int internal_scale(int v) {
    return v * 2;
}

int compute_distance(
    struct Point a,
    MetricId scale
) {
    int local_ref = (int)scale;
    return internal_scale(a.x + a.y + local_ref);
}
