# Homebrew formula for niceday. Copy to jasonmimick/homebrew-tap as
# Formula/niceday.rb. Users install with:
#   brew install jasonmimick/tap/niceday
#
# The release assets are bare binaries (no archives), one per platform, as built
# by .github/workflows/release.yml. Run ./update.sh <version> after each tag to
# set the version, URLs and sha256 values from the release's checksums.txt.
class Niceday < Formula
  desc "Clean up after coding agents: tow leftover worktrees to a reversible lot"
  homepage "https://github.com/jasonmimick/nice-day-repo"
  version "0.2.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/jasonmimick/nice-day-repo/releases/download/v0.2.0/niceday-darwin-arm64"
      sha256 "0000000000000000000000000000000000000000000000000000000000000000" # niceday-darwin-arm64
    end
    on_intel do
      url "https://github.com/jasonmimick/nice-day-repo/releases/download/v0.2.0/niceday-darwin-amd64"
      sha256 "0000000000000000000000000000000000000000000000000000000000000000" # niceday-darwin-amd64
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/jasonmimick/nice-day-repo/releases/download/v0.2.0/niceday-linux-arm64"
      sha256 "0000000000000000000000000000000000000000000000000000000000000000" # niceday-linux-arm64
    end
    on_intel do
      url "https://github.com/jasonmimick/nice-day-repo/releases/download/v0.2.0/niceday-linux-amd64"
      sha256 "0000000000000000000000000000000000000000000000000000000000000000" # niceday-linux-amd64
    end
  end

  # niceday shells out to git for every worktree and branch check.
  uses_from_macos "git"

  def install
    bin.install Dir["niceday-*"].first => "niceday"
  end

  test do
    assert_match "niceday v#{version}", shell_output("#{bin}/niceday version")
  end
end
