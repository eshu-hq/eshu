# Negative: def fake_comment_method; end
=begin
class FakeBlockClass
  def fake_block_method
  end
end
=end

FAKE_STR = "def fake_string_method; end"
FAKE_HEREDOC = <<~RUBY
  class FakeHeredocClass
    def fake_heredoc_fn
    end
  end
RUBY

module Helpers
  def format_item(
    name,
    suffix = ""
  )
    "#{name}#{suffix}"
  end
end

class BaseWorker
  def execute(val)
    val
  end
end

class JobWorker < BaseWorker
  def execute(val)
    _internal_step(val)
  end

  def _internal_step(val)
    val + 1
  end

  def self.build_default
    new
  end
end

def top_level_dispatch(x)
  x
end
