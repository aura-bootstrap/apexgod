#include "pipeline.h"

#include <windows.h>

#include <chrono>
#include <cmath>
#include <cstdint>
#include <iostream>
#include <map>
#include <memory>
#include <random>
#include <set>

#include <nlohmann/json.hpp>
#include <torch/cuda.h>

#include "detect.h"
#include "inpaint.h"
#include "job.h"
#include "media.h"
#include "ocr.h"
#include "propainter.h"
#include "scene.h"
#include "stage.h"

namespace vsr {
namespace {

constexpr int kSttnMaxLoadNum = 50;
constexpr int kTimelineExpand = 3;
constexpr int kReferenceLength = 10;
constexpr int kYXAxisDifference = 10;

struct TempDir {
    std::filesystem::path path;
    ~TempDir() {
        std::error_code ec;
        std::filesystem::remove_all(path, ec);
    }
};

std::filesystem::path executable_dir() {
    std::wstring buffer(32768, L'\0');
    DWORD length = GetModuleFileNameW(nullptr, buffer.data(), static_cast<DWORD>(buffer.size()));
    if (length == 0) throw JobError("invalid_path");
    buffer.resize(length);
    return std::filesystem::path(buffer).parent_path();
}

void emit(int64_t completed, int64_t total) {
    nlohmann::json line = {{"completed", completed}, {"total", total}};
    std::cout << line.dump() << '\n';
    std::cout.flush();
}

class Progress {
public:
    explicit Progress(int64_t source_frames) : source_(source_frames) {}
    void percentage(double value, bool finished = false) {
        int64_t mapped = static_cast<int64_t>(std::llround(value * source_ / 100.0));
        mapped = std::max<int64_t>(0, std::min(source_, mapped));
        if (mapped > last_ || finished) {
            emit(mapped, source_);
            last_ = mapped;
        }
    }
private:
    int64_t source_;
    int64_t last_ = -1;
};

struct DeviceChoice {
    torch::Device device = torch::Device(torch::kCPU);
    bool cuda = false;
};

DeviceChoice choose_device(const std::string& requested) {
    bool available = torch::cuda::is_available();
    if (requested == "cpu" || (requested == "auto" && !available)) {
        return {};
    }
    if (!available) {
        throw JobError("cuda_unavailable");
    }
    int index = 0;
    if (requested.rfind("cuda:", 0) == 0) {
        index = std::stoi(requested.substr(5));
    }
    return {torch::Device(torch::kCUDA, static_cast<c10::DeviceIndex>(index)), true};
}

int effective_clip_gap(const MediaInfo& info, bool cuda) {
    int clip_gap = kSttnMaxLoadNum;
    if (!cuda) return clip_gap;
#ifdef VSR_NATIVE_CUDA
    using MemGetInfo = int(__cdecl*)(size_t*, size_t*);
    HMODULE runtime = LoadLibraryW(L"cudart64_12.dll");
    if (runtime != nullptr) {
        auto mem_get_info = reinterpret_cast<MemGetInfo>(GetProcAddress(runtime, "cudaMemGetInfo"));
        size_t free_bytes = 0, total_bytes = 0;
        if (mem_get_info != nullptr && mem_get_info(&free_bytes, &total_bytes) == 0 && free_bytes > 0) {
            double bytes_per_frame = static_cast<double>(info.width) * info.height * 12.0;
            int max_frames = static_cast<int>(free_bytes / bytes_per_frame);
            max_frames = std::max(max_frames, 10);
            clip_gap = std::min(clip_gap, max_frames);
        }
        FreeLibrary(runtime);
    }
#endif
    return clip_gap;
}

using InpaintFn = std::function<std::vector<cv::Mat>(const std::vector<cv::Mat>&, const cv::Mat&)>;

cv::Mat mat_from_bytes(const MediaInfo& info, std::vector<uint8_t>& bytes) {
    return cv::Mat(info.height, info.width, CV_8UC3, bytes.data()).clone();
}

void write_frames(FrameWriter& writer, const MediaInfo& info, const std::vector<cv::Mat>& frames,
                  Progress& progress, int64_t& written) {
    for (const auto& frame : frames) {
        std::vector<uint8_t> bytes(frame.data, frame.data + static_cast<size_t>(info.width) * info.height * 3);
        writer.write(bytes);
        ++written;
        progress.percentage(static_cast<int>(100.0 * written / info.frame_count));
    }
}

void run_sttn_auto(FrameReader& reader, FrameWriter& writer, const MediaInfo& info,
                   const OcrBox& area, SttnInpaint& sttn, Progress& progress, bool cuda) {
    cv::Mat mask = create_mask(info.height, info.width, {area});
    const int clip_gap = effective_clip_gap(info, cuda);
    const int64_t total = info.frame_count;
    int64_t written = 0;
    for (int64_t start = 0; start < total; start += clip_gap) {
        int64_t end = std::min(start + clip_gap, total);
        std::vector<cv::Mat> frames;
        frames.reserve(static_cast<size_t>(end - start));
        std::vector<uint8_t> bytes;
        for (int64_t i = start; i < end; ++i) {
            if (!reader.read(bytes)) break;
            frames.push_back(mat_from_bytes(info, bytes));
        }
        if (frames.empty()) break;
        std::vector<cv::Mat> output = sttn(frames, mask);
        write_frames(writer, info, output, progress, written);
    }
}

void run_detected(FrameReader& reader, FrameWriter& writer, const MediaInfo& info,
                  const FrameBoxes& sub_list, const std::vector<FrameRange>& ranges,
                  const InpaintFn& inpaint, Progress& progress, bool expand_and_merge) {
    std::vector<FrameRange> effective = ranges;
    if (expand_and_merge) {
        effective = expand_frame_ranges(effective, kTimelineExpand, kTimelineExpand);
        effective = filter_and_merge_intervals(effective, kReferenceLength);
    }
    std::map<int, int> start_end;
    for (const auto& [start, end] : effective) {
        start_end[start] = static_cast<int>(std::min<int64_t>(end, info.frame_count));
    }
    int current = 0;
    int64_t written = 0;
    std::vector<uint8_t> bytes;
    while (reader.read(bytes)) {
        ++current;
        auto found = start_end.find(current);
        if (found == start_end.end()) {
            write_frames(writer, info, {mat_from_bytes(info, bytes)}, progress, written);
            continue;
        }
        const int start_frame = current;
        const int end_frame = found->second;
        std::vector<cv::Mat> frames = {mat_from_bytes(info, bytes)};
        while (current < end_frame && reader.read(bytes)) {
            ++current;
            frames.push_back(mat_from_bytes(info, bytes));
        }
        std::vector<OcrBox> coordinates;
        for (int index = start_frame; index < end_frame; ++index) {
            auto boxes = sub_list.find(index);
            if (boxes == sub_list.end()) continue;
            for (const auto& box : boxes->second) {
                if ((box.ymax - box.ymin) - (box.xmax - box.xmin) > kYXAxisDifference) continue;
                if (std::find(coordinates.begin(), coordinates.end(), box) == coordinates.end()) {
                    coordinates.push_back(box);
                }
            }
        }
        cv::Mat mask = create_mask(info.height, info.width, coordinates);
        for (const auto& batch : batch_generator(static_cast<int>(frames.size()), kSttnMaxLoadNum)) {
            std::vector<cv::Mat> chunk;
            chunk.reserve(batch.size());
            for (int index : batch) chunk.push_back(frames[static_cast<size_t>(index)]);
            write_frames(writer, info, inpaint(chunk, mask), progress, written);
        }
    }
}

void run_propainter(FrameReader& reader, FrameWriter& writer, const MediaInfo& info,
                    const FrameBoxes& sub_list, const std::vector<FrameRange>& ranges,
                    const std::filesystem::path& model_dir, const std::filesystem::path& lama_model,
                    const torch::Device& device, bool cuda, Progress& progress) {
    std::map<int, int> start_end;
    for (const auto& [start, end] : ranges) {
        start_end[start] = static_cast<int>(std::min<int64_t>(end, info.frame_count));
    }
    const int max_load = cuda ? 20 : 10;
    std::unique_ptr<ProPainterInpaint> propainter;
    std::unique_ptr<LamaInpaint> lama;
    int current = 0;
    int64_t written = 0;
    std::vector<uint8_t> bytes;
    while (reader.read(bytes)) {
        ++current;
        auto found = start_end.find(current);
        if (found == start_end.end()) {
            write_frames(writer, info, {mat_from_bytes(info, bytes)}, progress, written);
            continue;
        }
        const int start_frame = current;
        const int end_frame = found->second;
        std::vector<cv::Mat> frames = {mat_from_bytes(info, bytes)};
        while (current < end_frame && reader.read(bytes)) {
            ++current;
            frames.push_back(mat_from_bytes(info, bytes));
        }
        auto boxes = sub_list.find(start_frame);
        if (boxes == sub_list.end()) throw JobError("subtitle_mask_missing");
        cv::Mat mask = create_mask(info.height, info.width, boxes->second);
        for (const auto& batch : batch_generator(static_cast<int>(frames.size()), max_load)) {
            std::vector<cv::Mat> chunk;
            chunk.reserve(batch.size());
            for (int index : batch) chunk.push_back(frames[static_cast<size_t>(index)]);
            if (chunk.size() == 1) {
                if (!lama) lama = std::make_unique<LamaInpaint>(lama_model, device);
                write_frames(writer, info, {lama->inpaint_single(chunk[0], mask)}, progress, written);
            } else {
                if (!propainter) propainter = std::make_unique<ProPainterInpaint>(model_dir, device);
                write_frames(writer, info, (*propainter)(chunk, mask), progress, written);
            }
        }
    }
}

} // namespace

void execute(const Job& job) {
    const std::filesystem::path ffmpeg = executable_dir() / "ffmpeg.exe";
    if (!std::filesystem::is_regular_file(ffmpeg)) throw JobError("ffmpeg_missing");
    MediaInfo info = probe_media(ffmpeg, job.input);
    DeviceChoice choice = choose_device(job.device);
    TempDir work;
    work.path = std::filesystem::temp_directory_path() /
                ("fengshen-vsr-native-" + std::to_string(GetCurrentProcessId()) + "-" +
                 std::to_string(std::chrono::steady_clock::now().time_since_epoch().count()));
    std::filesystem::create_directories(work.path);
    auto staged = stage_models(job.models, work.path / "models");
    Progress progress(info.frame_count);
    emit(0, info.frame_count);
    const OcrBox area{0, info.width, static_cast<int>(info.height * job.band_start), info.height};
    const auto silent_video = work.path / "silent.mp4";
    const auto generated = work.path / "generated.mp4";
    {
        FrameWriter writer(ffmpeg, silent_video, info);
        if (job.inpaint_mode == "sttn-auto") {
            SttnInpaint sttn(staged.at("vsr-sttn-auto") / "sttn-auto.ts", choice.device, true);
            FrameReader reader(ffmpeg, job.input, info);
            run_sttn_auto(reader, writer, info, area, sttn, progress, choice.cuda);
        } else {
            TextDetector detector(staged.at(ocr_asset_id(job.ocr_model)) / "inference.onnx");
            FrameBoxes sub_list;
            {
                FrameReader detect_reader(ffmpeg, job.input, info);
                sub_list = find_subtitle_frames(detect_reader, info.frame_count, sample_step(info.fps), area, detector,
                                                [&](int64_t current) {
                                                    progress.percentage(std::floor((100.0 * current / info.frame_count) / 2.0));
                                                });
            }
            std::vector<FrameRange> ranges = continuous_ranges_same_mask(sub_list);
            FrameReader reader(ffmpeg, job.input, info);
            if (sub_list.empty()) {
                run_detected(reader, writer, info, sub_list, ranges, opencv_inpaint, progress, true);
            } else if (job.inpaint_mode == "propainter") {
                std::vector<int> scene_points;
                {
                    FrameReader scene_reader(ffmpeg, job.input, info);
                    scene_points = scene_division_points(scene_reader, info.width, info.height);
                }
                std::vector<FrameRange> scene_ranges = split_range_by_scene(ranges, scene_points);
                run_propainter(reader, writer, info, sub_list, scene_ranges,
                               staged.at("vsr-propainter"), staged.at("vsr-lama") / "big-lama.pt",
                               choice.device, choice.cuda, progress);
            } else if (job.inpaint_mode == "sttn-det") {
                SttnInpaint sttn(staged.at("vsr-sttn-det") / "sttn-det.ts", choice.device, false);
                run_detected(reader, writer, info, sub_list, ranges,
                             [&](const std::vector<cv::Mat>& frames, const cv::Mat& mask) { return sttn(frames, mask); },
                             progress, true);
            } else if (job.inpaint_mode == "lama") {
                LamaInpaint lama(staged.at("vsr-lama") / "big-lama.pt", choice.device);
                run_detected(reader, writer, info, sub_list, ranges,
                             [&](const std::vector<cv::Mat>& frames, const cv::Mat& mask) { return lama(frames, mask); },
                             progress, true);
            } else {
                run_detected(reader, writer, info, sub_list, ranges, opencv_inpaint, progress, true);
            }
        }
        writer.finish();
    }
    merge_audio(ffmpeg, job.input, silent_video, generated);
    MediaInfo output_info = probe_media(ffmpeg, generated);
    if (std::llabs(output_info.frame_count - info.frame_count) > 1 || std::abs(output_info.fps - info.fps) > 0.01) {
        throw JobError("output_timeline_mismatch");
    }
    if (output_info.width != info.width || output_info.height != info.height) {
        throw JobError("output_dimensions_mismatch");
    }
    std::filesystem::create_directories(job.output.parent_path());
    std::error_code ec;
    std::filesystem::copy_file(generated, job.output, std::filesystem::copy_options::overwrite_existing, ec);
    if (ec) throw JobError("missing_output");
    emit(info.frame_count, info.frame_count);
}

} // namespace vsr
