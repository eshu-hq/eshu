package demo

// Negative: fun fakeLineComment(): Int = 1
/* Negative:
class FakeBlockClass {
    fun fakeBlockMethod() {}
}
*/

val fakeRaw = """
    class FakeRawClass {
        fun fakeRawMethod() {}
    }
"""

interface Processor {
    fun process(value: Int): Int
}

enum class Mode {
    FAST,
    SAFE
}

object Defaults {
    fun defaultSeed(): Int {
        return 42
    }
}

fun topCompute(
    a: Int,
    b: Int
): Int {
    fun nestedAdjust(x: Int): Int {
        return x + 1
    }
    return nestedAdjust(a + b)
}

@Service
class OrderProcessor : Processor {
    override fun process(value: Int): Int {
        return secretScale(value)
    }

    fun topCompute(x: Int): Int {
        return x
    }

    private fun secretScale(v: Int): Int {
        return v * 2
    }

    @Test
    fun verifyProcess() {
        process(1)
    }
}
