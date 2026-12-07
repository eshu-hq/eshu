# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
#
# Proof-only image for the whisper.cpp media transcript engine sandbox proof
# (#9729). scripts/verify-media-transcript-sandbox.sh builds and runs it. It
# is not a runtime image and is not published.
#
# #12080 exception: unlike the published images, the proof stage does not
# carry the root runtime's Alpine base-package floors (busybox/musl/zlib/
# libssl3). This image is never pushed to a registry and runs only as a
# one-shot local proof under the sandbox script, so the risk is accepted
# here instead of re-pinning it on every Alpine security update; its exact
# apk pins still fail the build when Alpine supersedes them.
#
# Stages:
#   whisper  - builds whisper-cli from the pinned v1.9.5 tag commit, static
#              ggml/whisper libraries, CPU only, no ffmpeg/SDL/curl.
#   model    - fetches ggml-base.en.bin at a pinned Hugging Face revision and
#              verifies its sha256 at build time.
#   fixture  - synthesizes the speech fixtures offline with espeak-ng. Both
#              carry a password canary that redaction must remove. speech.wav
#              says marker and value together. speech-split.wav puts an SSML
#              silence between them so the value lands in its own segment
#              (#9786). speech-apikey.wav, speech-apikey-split.wav, and
#              speech-pin.wav carry the spoken "API key" and "PIN" keyword
#              forms (#9788), the second with the value in its own segment.
#              speech-before.wav speaks the value before the keyword, after a
#              silence (#9792). speech-before-split.wav puts a sentence between
#              the value and the keyword.
#   proof    - alpine runtime with the binary, model, fixture, and the static
#              Go test binary compiled with -tags whispercpp_sandbox.
#
# Pins: the frontend and base image by digest, whisper.cpp by tag plus commit
# check, the model by sha256, and every apk package by exact version
# (resolved from the alpine 3.21 repository on 2026-11-01). Alpine drops
# superseded versions from a stable branch, so a security update makes this
# build fail at `apk add` instead of silently changing packages. Re-pin with:
#   docker run --rm <ESHU_ALPINE_IMAGE> sh -c 'apk update && apk policy <pkg>'
# The built whisper-cli digest is not reproducible across toolchains; the
# proof script hashes the binary it built and verifies that digest in New.

ARG ESHU_ALPINE_IMAGE=alpine:3.21@sha256:48b0309ca019d89d40f670aa1bc06e426dc0931948452e8491e3d65087abc07d

FROM ${ESHU_ALPINE_IMAGE} AS whisper
ARG WHISPER_CPP_TAG=v1.9.5
ARG WHISPER_CPP_COMMIT=d1be6fde11ac6e0407606b4e42fe72d34add8037
RUN apk add --no-cache build-base=0.5-r3 cmake=3.31.1-r0 git=2.47.3-r0
RUN git clone --depth 1 --branch "${WHISPER_CPP_TAG}" https://github.com/ggml-org/whisper.cpp /src \
	&& test "$(git -C /src rev-parse HEAD)" = "${WHISPER_CPP_COMMIT}"
RUN cmake -S /src -B /build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
	-DGGML_NATIVE=OFF -DGGML_OPENMP=OFF -DWHISPER_BUILD_TESTS=OFF \
	-DWHISPER_BUILD_SERVER=OFF -DWHISPER_SDL2=OFF -DWHISPER_FFMPEG=OFF -DWHISPER_CURL=OFF \
	&& cmake --build /build --target whisper-cli -j "$(nproc)" \
	&& install -D -m 0555 /build/bin/whisper-cli /out/whisper-cli

FROM ${ESHU_ALPINE_IMAGE} AS model
ADD --checksum=sha256:a03779c86df3323075f5e796cb2ce5029f00ec8869eee3fdfb897afe36c6d002 \
	https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/ggml-base.en.bin \
	/out/ggml-base.en.bin

FROM ${ESHU_ALPINE_IMAGE} AS fixture
RUN apk add --no-cache espeak-ng=1.51.1-r1 ffmpeg=6.1.2-r1
RUN mkdir -p /out && espeak-ng -v en-us -s 140 -w /out/speech.wav \
	"Please restart the payments worker before noon. The password is swordfish."
RUN espeak-ng -v en-us -s 140 -m -w /out/speech-split.wav \
	'The password is as follows. <break time="3s"/> Swordfish.'
RUN espeak-ng -v en-us -s 140 -w /out/speech-apikey.wav \
	"The API key is swordfish."
RUN espeak-ng -v en-us -s 140 -m -w /out/speech-apikey-split.wav \
	'The API key is. <break time="3s"/> Swordfish.'
RUN espeak-ng -v en-us -s 140 -w /out/speech-pin.wav \
	"The PIN is swordfish."
RUN espeak-ng -v en-us -s 140 -m -w /out/speech-before.wav \
	'Swordfish. <break time="3s"/> The password is.'
RUN espeak-ng -v en-us -s 140 -m -w /out/speech-before-split.wav \
	'Swordfish. <break time="2s"/> Write it down. <break time="2s"/> That is the password.'
# Noisy condition (#10073): deterministic white-noise mix of speech.wav at
# ~10 dB SNR (noise gain 0.316 ~= -10 dB). anoisesrc seed=42 pins the noise
# sample, so every build mixes the identical bytes. Report-only until the
# recorded-speech corpus lands; the ground truth is speech.txt.
RUN ffmpeg -hide_banner -loglevel error \
	-i /out/speech.wav -f lavfi -i "anoisesrc=color=white:seed=42:duration=7:sample_rate=22050" \
	-filter_complex "[1:a]aformat=sample_rates=22050:channel_layouts=mono,volume=0.316[noise];[0:a][noise]amix=inputs=2:duration=first:normalize=0" \
	-ar 22050 -ac 1 -y /out/speech-noisy10db.wav
# Ground-truth transcripts for the WER eval (#10073): the spoken words
# without SSML breaks. The eval test reads <name>.txt as the reference for
# <name>.wav. Keep in sync with the espeak-ng lines above.
RUN cd /out \
	&& printf '%s\n' "Please restart the payments worker before noon. The password is swordfish." > speech.txt \
	&& printf '%s\n' "The password is as follows. Swordfish." > speech-split.txt \
	&& printf '%s\n' "The API key is swordfish." > speech-apikey.txt \
	&& printf '%s\n' "The API key is. Swordfish." > speech-apikey-split.txt \
	&& printf '%s\n' "The PIN is swordfish." > speech-pin.txt \
	&& printf '%s\n' "Swordfish. The password is." > speech-before.txt \
	&& printf '%s\n' "Swordfish. Write it down. That is the password." > speech-before-split.txt \
	&& cp speech.txt speech-noisy10db.txt

FROM ${ESHU_ALPINE_IMAGE} AS proof
RUN apk add --no-cache libstdc++=14.2.0-r4 libgcc=14.2.0-r4 \
	&& mkdir -p -m 0755 /opt/whisper/bin /opt/whisper/models /opt/whisper/fixtures /opt/whisper/proof
COPY --from=whisper /out/whisper-cli /opt/whisper/bin/whisper-cli
COPY --from=model --chmod=0444 /out/ggml-base.en.bin /opt/whisper/models/ggml-base.en.bin
COPY --from=fixture --chmod=0444 /out/speech.wav /opt/whisper/fixtures/speech.wav
COPY --from=fixture --chmod=0444 /out/speech-split.wav /opt/whisper/fixtures/speech-split.wav
COPY --from=fixture --chmod=0444 /out/speech-apikey.wav /opt/whisper/fixtures/speech-apikey.wav
COPY --from=fixture --chmod=0444 /out/speech-apikey-split.wav /opt/whisper/fixtures/speech-apikey-split.wav
COPY --from=fixture --chmod=0444 /out/speech-pin.wav /opt/whisper/fixtures/speech-pin.wav
COPY --from=fixture --chmod=0444 /out/speech-before.wav /opt/whisper/fixtures/speech-before.wav
COPY --from=fixture --chmod=0444 /out/speech-before-split.wav /opt/whisper/fixtures/speech-before-split.wav
COPY --from=fixture --chmod=0444 /out/speech-noisy10db.wav /opt/whisper/fixtures/speech-noisy10db.wav
COPY --from=fixture --chmod=0444 /out/speech.txt /opt/whisper/fixtures/speech.txt
COPY --from=fixture --chmod=0444 /out/speech-noisy10db.txt /opt/whisper/fixtures/speech-noisy10db.txt
COPY --chmod=0555 whispercpp.test /opt/whisper/proof/whispercpp.test
USER 65532:65532
ENTRYPOINT ["/opt/whisper/proof/whispercpp.test"]
