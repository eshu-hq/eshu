# OCR sandbox proof image (#9728). Not a product image: the runtime image in
# the repository-root Dockerfile does not ship tesseract.
#
# Stage "fixtures" renders the proof images. Stage "proof" holds only the
# pinned tesseract binary, the pinned eng.traineddata, the fixtures, and the
# statically linked engine test binary built by scripts/prove-ocr-sandbox.sh.
# Network is used only while building; the proof run uses --network none.

ARG ESHU_ALPINE_IMAGE=alpine:3.21@sha256:48b0309ca019d89d40f670aa1bc06e426dc0931948452e8491e3d65087abc07d

FROM ${ESHU_ALPINE_IMAGE} AS fixtures
RUN apk add --no-cache "imagemagick=7.1.1.41-r0" "imagemagick-jpeg=7.1.1.41-r0" \
        "imagemagick-webp=7.1.1.41-r0" "font-dejavu=2.37-r5"
# Mixed-case proportional text (DejaVu Sans) plus two synthetic PII canaries
# that ocr.Extract must redact. Keep these lines in sync with
# liveFixtureLines in go/internal/collector/document/ocr/tesseract/sandbox_proof_test.go.
RUN mkdir /fixtures && cd /fixtures \
    && magick -size 900x200 xc:white -font /usr/share/fonts/dejavu/DejaVuSans.ttf \
        -pointsize 28 -fill black \
        -annotate +20+50 "Deploy the Checkout Service to staging" \
        -annotate +20+100 "password: Hunter2CanaryValue" \
        -annotate +20+150 "Contact alice.canary@example.com today" \
        base.png \
    && magick base.png -strip fixture.png \
    && magick base.png -strip -quality 92 fixture.jpg \
    && magick base.png -strip fixture.gif \
    && magick base.png -strip -define webp:lossless=true fixture.webp \
    && rm base.png
# Two form layouts for the label and value rule in ocr.Extract (#9782). In
# form-stacked.png the value is on the line below its label. In
# form-columns.png tesseract reads each column as a block, so the value lands
# five regions after its label, past the reading-order window, on the same
# row. Tesseract keeps a three-row version of this layout on one line per row,
# so it takes the five rows. Keep both in sync with liveFormFixtures in
# sandbox_proof_test.go.
RUN cd /fixtures \
    && magick -size 900x300 xc:white -font /usr/share/fonts/dejavu/DejaVuSans.ttf \
        -pointsize 28 -fill black \
        -annotate +20+50 "Deploy the Checkout Service to staging" \
        -annotate +20+100 "Password:" \
        -annotate +20+150 "Hunter2CanaryValue" \
        -annotate +20+200 "Rotate the staging keys every week" \
        -annotate +20+250 "Ask the platform team for access" \
        -strip form-stacked.png \
    && magick -size 1200x240 xc:white -font /usr/share/fonts/dejavu/DejaVuSans.ttf \
        -pointsize 22 -fill black \
        -annotate +20+40 "Accounts for the staging cluster live" \
        -annotate +20+75 "in the shared vault and rotate weekly" \
        -annotate +20+110 "Password:" \
        -annotate +20+145 "Owner:" \
        -annotate +20+180 "Region:" \
        -annotate +640+40 "The checkout team owns these and they" \
        -annotate +640+75 "expire at the end of each quarter so" \
        -annotate +640+110 "Hunter2CanaryValue" \
        -annotate +640+145 "platform" \
        -annotate +640+180 "useast" \
        -strip form-columns.png

# A PEM private key whose body runs far past the two-region label window
# (#9799). Tesseract reads one region per line, so the body is nine regions
# after the armor line. Keep it in sync with liveKeyBody in
# sandbox_proof_test.go.
RUN cd /fixtures \
    && magick -size 900x510 xc:white -pointsize 20 -fill black \
        -font /usr/share/fonts/dejavu/DejaVuSans.ttf -annotate +20+40 "Deploy the Checkout Service to staging" \
        -font /usr/share/fonts/dejavu/DejaVuSansMono.ttf \
        -annotate +20+80 "-----BEGIN PRIVATE KEY-----" \
        -annotate +20+108 "zwZWdfRLgxL+Z1bvxbT7WrKL8ozFiA2auK7Z7GtQbU4WWEOCV81K2LSnAwqRzZHb" \
        -annotate +20+136 "4gzQt8HQT0PMPSlWW0Sao/dgPuXJkBGrbwzrzx1vLXEvz4dncnNobfxl4K41gIlp" \
        -annotate +20+164 "9Qg3l0Ukw4YwrZsAtlYVh1d0szAOZAnV4ah17kZCNnJEH1mvlYMyzWh6qQQ5x1Wu" \
        -annotate +20+192 "gaj7wX98VJe6BOq/JqAjBo0hVRGyEGrdlU4H1dYO+VijuJZWtKOQRTLEwVtdUrGr" \
        -annotate +20+220 "3YnWOS/BdwMe4KUV4vgoFyCmUQBkllP/2JFtUoqpEwidTCkz1dW0GbehUM3ADZQX" \
        -annotate +20+248 "mHgX3TAEy5JVdr3Q9LvUd+aM3ZWR8fWgVJeed1yJegpq/YMDE3HoYGlXigBlZuOU" \
        -annotate +20+276 "sxSnhZ5HDtdSKwCtowfTJCDWbcrgJA3O3Kv/2whpsOifIEcipNinfb44ChJxPCk/" \
        -annotate +20+304 "42peNkyaIj6+rKCGKQ0Y2CCPpbaNB3kXRkW1NnX1xMJimgUjPEIg8yQl9bn5ggX6" \
        -annotate +20+332 "kTYqQdtJd3SArzKB2L26NKA=" \
        -annotate +20+360 "-----END PRIVATE KEY-----" \
        -font /usr/share/fonts/dejavu/DejaVuSans.ttf \
        -annotate +20+400 "Review the owner list" \
        -annotate +20+440 "Rotate the staging keys every week" \
        -annotate +20+480 "Ask the platform team for access" \
        -strip key-body.png

# Ground-truth transcripts for the WER eval (#10073). The eval test
# (wer_eval_test.go) reads <base>.txt as the reference for
# <base>[-light|-medium|-heavy].png. Keep every line in sync with the
# -annotate strings above; the eval script diffs them against this recipe.
RUN cd /fixtures \
    && printf '%s\n' \
        "Deploy the Checkout Service to staging" \
        "password: Hunter2CanaryValue" \
        "Contact alice.canary@example.com today" \
        > fixture.txt \
    && printf '%s\n' \
        "Deploy the Checkout Service to staging" \
        "Password:" \
        "Hunter2CanaryValue" \
        "Rotate the staging keys every week" \
        "Ask the platform team for access" \
        > form-stacked.txt \
    && printf '%s\n' \
        "Deploy the Checkout Service to staging" \
        "-----BEGIN PRIVATE KEY-----" \
        "zwZWdfRLgxL+Z1bvxbT7WrKL8ozFiA2auK7Z7GtQbU4WWEOCV81K2LSnAwqRzZHb" \
        "4gzQt8HQT0PMPSlWW0Sao/dgPuXJkBGrbwzrzx1vLXEvz4dncnNobfxl4K41gIlp" \
        "9Qg3l0Ukw4YwrZsAtlYVh1d0szAOZAnV4ah17kZCNnJEH1mvlYMyzWh6qQQ5x1Wu" \
        "gaj7wX98VJe6BOq/JqAjBo0hVRGyEGrdlU4H1dYO+VijuJZWtKOQRTLEwVtdUrGr" \
        "3YnWOS/BdwMe4KUV4vgoFyCmUQBkllP/2JFtUoqpEwidTCkz1dW0GbehUM3ADZQX" \
        "mHgX3TAEy5JVdr3Q9LvUd+aM3ZWR8fWgVJeed1yJegpq/YMDE3HoYGlXigBlZuOU" \
        "sxSnhZ5HDtdSKwCtowfTJCDWbcrgJA3O3Kv/2whpsOifIEcipNinfb44ChJxPCk/" \
        "42peNkyaIj6+rKCGKQ0Y2CCPpbaNB3kXRkW1NnX1xMJimgUjPEIg8yQl9bn5ggX6" \
        "kTYqQdtJd3SArzKB2L26NKA=" \
        "-----END PRIVATE KEY-----" \
        "Review the owner list" \
        "Rotate the staging keys every week" \
        "Ask the platform team for access" \
        > key-body.txt

# Deterministic degradation ladder (#10073) over the basic, form-stacked,
# and key-body layouts. form-columns is a layout probe, not accuracy
# material, so it has no ladder. light = JPEG q60 recompress + 1-degree
# skew; medium = + seeded Gaussian noise + downscale/upscale round-trip;
# heavy = + blur + contrast reduction. -seed 42 pins the noise sampler: two
# builds emit byte-identical ladders (rerun hash check during review).
RUN cd /fixtures \
    && for base in fixture form-stacked key-body; do \
        magick "${base}.png" -quality 60 "/tmp/${base}-q60.jpg" && \
        magick "/tmp/${base}-q60.jpg" -background white -rotate 1 +repage -strip "${base}-light.png" && \
        magick "${base}-light.png" -seed 42 -attenuate 0.2 +noise Gaussian -resize 50% -resize 200% -strip "${base}-medium.png" && \
        magick "${base}-medium.png" -blur 0x1.5 -brightness-contrast 0x-20 -strip "${base}-heavy.png" && \
        rm -f "/tmp/${base}-q60.jpg"; \
    done

FROM ${ESHU_ALPINE_IMAGE} AS proof
# Every package that owns an object ldd lists for /usr/bin/tesseract (15
# objects, 15 packages, from `apk info -W`), plus the model package, at its
# exact Alpine-signed version. The same versions install on arm64 and amd64.
# A version that leaves the Alpine 3.21 index fails the build instead of
# floating. Only a pin equal to the version the base image already installs
# (musl 1.2.5-r11, zlib 1.3.2-r0 on the pinned base) skips the index. The musl
# and zlib pins below are upgrades, so they fail the build when their version
# leaves the index. The per-arch digests in scripts/prove-ocr-sandbox.sh are the
# fail-closed backstop. Keep these in step with those digests. The busybox
# set is not an ldd owner; it is pinned because the base ships it at r14
# and CVE-2026-140044 needs r15 (#12080), the same upgrade shape as the
# musl and zlib pins, so it fails closed when r15 leaves the index.
RUN apk add --no-cache \
        "tesseract-ocr=5.5.0-r0" "tesseract-ocr-data-eng=5.5.0-r0" \
        "leptonica=1.84.1-r0" "libwebp=1.4.0-r0" "libwebpmux=1.4.0-r0" \
        "libsharpyuv=1.4.0-r0" "musl=1.2.5-r12" "libgcc=14.2.0-r4" \
        "libgomp=14.2.0-r4" "libstdc++=14.2.0-r4" "giflib=5.2.2-r2" \
        "libjpeg-turbo=3.0.4-r0" "libpng=1.6.59-r0" "tiff=4.7.2-r0" \
        "zlib=1.4-r0" "zstd-libs=1.6.0-r1" \
        "busybox=1.37.0-r15" "busybox-binsh=1.37.0-r15" "ssl_client=1.37.0-r15"
COPY --from=fixtures /fixtures/ /ocr/fixtures/
COPY ocr-sandbox.test /ocr/ocr-sandbox.test
USER 65532:65532
WORKDIR /ocr
ENTRYPOINT ["/ocr/ocr-sandbox.test"]
