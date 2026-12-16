#pragma once

#include <cstdint>
#include <filesystem>
#include <string>
#include <vector>

namespace vsr {

struct MediaInfo {
    int width = 0;
    int height = 0;
    double fps = 0.0;
    std::string fps_expression;
    int64_t frame_count = 0;
    bool has_audio = false;
};

MediaInfo probe_media(const std::filesystem::path& ffmpeg, const std::filesystem::path& input);

// Streams raw BGR24 frames from an FFmpeg decode pipe. One instance is a single
// sequential pass over the source; detection and inpainting use separate passes.
class FrameReader {
public:
    FrameReader(const std::filesystem::path& ffmpeg, const std::filesystem::path& input, const MediaInfo& info);
    ~FrameReader();
    FrameReader(const FrameReader&) = delete;
    FrameReader& operator=(const FrameReader&) = delete;
    bool read(std::vector<uint8_t>& frame);
    int64_t frames_read() const { return frames_read_; }
private:
    struct Impl;
    Impl* impl_ = nullptr;
    int64_t frames_read_ = 0;
};

class FrameWriter {
public:
    FrameWriter(const std::filesystem::path& ffmpeg, const std::filesystem::path& output, const MediaInfo& info);
    ~FrameWriter();
    FrameWriter(const FrameWriter&) = delete;
    FrameWriter& operator=(const FrameWriter&) = delete;
    void write(const std::vector<uint8_t>& frame);
    void finish();
private:
    struct Impl;
    Impl* impl_ = nullptr;
    bool finished_ = false;
};

void merge_audio(const std::filesystem::path& ffmpeg, const std::filesystem::path& input,
                 const std::filesystem::path& silent_video, const std::filesystem::path& output);

} // namespace vsr
