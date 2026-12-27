// Negative: func fakeLineComment() -> Int { return 0 }
/* Negative:
class FakeBlockSwift {
    func fakeMethod() {}
}
*/

let fakeMultiline = """
struct FakeStringStruct {
    func fakeStringFunc() {}
}
"""

protocol IdentifiableItem {
    func identifier() -> String
}

typealias ScoreValue = Int

struct Point {
    let x: Int
    let y: Int
}

enum Direction {
    case north
    case south
}

func computeScore<T>(
    item: T,
    bonus: ScoreValue
) -> Int {
    func innerBonus(_ v: Int) -> Int {
        return v + 1
    }
    _ = item
    return innerBonus(bonus)
}

@MainActor
class ScoreEngine: IdentifiableItem {
    init() {
    }

    func identifier() -> String {
        return "engine"
    }

    func computeScore(_ n: Int) -> Int {
        return secretAdjust(n)
    }

    private func secretAdjust(_ v: Int) -> Int {
        return v * 2
    }
}
