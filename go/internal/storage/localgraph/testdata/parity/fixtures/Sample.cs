// Negative: public class FakeLineClass { public void FakeMethod() {} }
/* Negative:
public interface IFakeBlock {
    void FakeOp();
}
*/

namespace Demo;

public interface IWorker
{
    int Execute(int input);
}

public struct Point2D
{
    public int X;
    public int Y;
}

public enum JobStatus
{
    Pending,
    Done
}

public record JobRecord(string Id);

[Serializable]
public class BatchWorker : IWorker
{
    private const string FakeCode = @"public void FakeVerbatim() {}";

    public BatchWorker()
    {
    }

    public int Execute(
        int input
    )
    {
        int LocalAdjust(int n)
        {
            return n + 1;
        }
        return HelperCalc(LocalAdjust(input));
    }

    private int HelperCalc(int val)
    {
        return val * 2;
    }

    [Fact]
    public void VerifyExecute()
    {
        Execute(1);
    }
}

public class ShadowWorker
{
    public int Execute(int x)
    {
        return x;
    }
}
