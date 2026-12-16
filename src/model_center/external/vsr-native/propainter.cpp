#include "propainter.h"

#include <algorithm>
#include <cstring>
#include <fstream>
#include <vector>

#include <opencv2/imgproc.hpp>

#include "inpaint.h"
#include "job.h"

namespace vsr {
namespace {

constexpr int kMaskDilation = 4;
constexpr int kNeighborLength = 10;
constexpr int kRefStride = 10;

torch::jit::Module load_module(const std::filesystem::path& path, const torch::Device& device) {
    std::ifstream stream(path, std::ios::binary);
    if (!stream) throw JobError("model_not_found");
    return torch::jit::load(stream, device);
}

torch::Tensor frames_to_tensor(const std::vector<cv::Mat>& frames) {
    std::vector<torch::Tensor> items;
    items.reserve(frames.size());
    for (const auto& bgr : frames) {
        cv::Mat rgb;
        cv::cvtColor(bgr, rgb, cv::COLOR_BGR2RGB);
        torch::Tensor item = torch::from_blob(rgb.data, {rgb.rows, rgb.cols, 3},
                                              torch::TensorOptions().dtype(torch::kUInt8))
                                 .permute({2, 0, 1}).to(torch::kFloat32).div(127.5).sub(1.0).clone();
        items.push_back(std::move(item));
    }
    return torch::stack(items).unsqueeze(0);
}

torch::Tensor mask_to_tensor(const cv::Mat& mask, int length) {
    cv::Mat dilated;
    cv::Mat kernel = cv::getStructuringElement(cv::MORPH_CROSS, cv::Size(3, 3));
    cv::dilate(mask, dilated, kernel, cv::Point(-1, -1), kMaskDilation,
               cv::BORDER_CONSTANT, cv::Scalar(0));
    torch::Tensor item = torch::from_blob(dilated.data, {1, dilated.rows, dilated.cols},
                                          torch::TensorOptions().dtype(torch::kUInt8))
                             .to(torch::kFloat32).div(255.0).gt(0.1).to(torch::kFloat32).clone();
    return item.unsqueeze(0).repeat({1, length, 1, 1, 1});
}

cv::Mat rgb_tensor_to_bgr(const torch::Tensor& value) {
    torch::Tensor cpu = value.detach().to(torch::kCPU).to(torch::kFloat32).clamp(0.0, 1.0)
                            .mul(255.0).to(torch::kUInt8).permute({1, 2, 0}).contiguous();
    cv::Mat rgb(static_cast<int>(cpu.size(0)), static_cast<int>(cpu.size(1)), CV_8UC3);
    std::memcpy(rgb.data, cpu.data_ptr(), static_cast<size_t>(cpu.numel()));
    cv::Mat bgr;
    cv::cvtColor(rgb, bgr, cv::COLOR_RGB2BGR);
    return bgr;
}

std::vector<int64_t> reference_indices(int mid, const std::vector<int64_t>& neighbors,
                                       int length, int ref_num) {
    std::vector<int64_t> result;
    auto is_neighbor = [&](int64_t index) {
        return std::find(neighbors.begin(), neighbors.end(), index) != neighbors.end();
    };
    if (ref_num == -1) {
        for (int64_t i = 0; i < length; i += kRefStride) {
            if (!is_neighbor(i)) result.push_back(i);
        }
        return result;
    }
    int64_t start = std::max<int64_t>(0, mid - kRefStride * (ref_num / 2));
    int64_t end = std::min<int64_t>(length, mid + kRefStride * (ref_num / 2));
    for (int64_t i = start; i < end; i += kRefStride) {
        if (is_neighbor(i)) continue;
        if (static_cast<int>(result.size()) > ref_num) break;
        result.push_back(i);
    }
    return result;
}

std::pair<torch::Tensor, torch::Tensor> tuple_tensors(const torch::jit::IValue& value) {
    auto tuple = value.toTuple();
    return {tuple->elements()[0].toTensor(), tuple->elements()[1].toTensor()};
}

} // namespace

ProPainterInpaint::ProPainterInpaint(const std::filesystem::path& model_dir, const torch::Device& device)
    : device_(device), use_half_(device.is_cuda()) {
    try {
        raft_ = load_module(model_dir / "raft-things.ts", device_);
        flow_ = load_module(model_dir / "recurrent_flow_completion.ts", device_);
        model_ = load_module(model_dir / "ProPainter.ts", device_);
        raft_.eval();
        flow_.eval();
        model_.eval();
        if (use_half_) {
            // The exported ProPainter 5-D index_select has no CUDA Half kernel in LibTorch 2.7.1.
            flow_.to(device_, torch::kFloat16);
        }
    } catch (const c10::Error& error) {
        throw JobError(("propainter_model_load_failed " + std::string(error.what())).c_str());
    }
}

std::vector<cv::Mat> ProPainterInpaint::inpaint_clip(const std::vector<cv::Mat>& frames,
                                                     const cv::Mat& mask) {
    const int length = static_cast<int>(frames.size());
    if (length < 2) throw JobError("propainter_single_frame");
    torch::NoGradGuard no_grad;
    torch::Tensor original = frames_to_tensor(frames).to(device_);
    torch::Tensor masks = mask_to_tensor(mask, length).to(device_);
    torch::Tensor flow_masks = masks.clone();
    torch::Tensor flows_forward, flows_backward;
    int short_clip = original.size(-1) <= 640 ? 12 : (original.size(-1) <= 720 ? 8 : (original.size(-1) <= 1280 ? 4 : 2));
    try {
        if (length > short_clip) {
            std::vector<torch::Tensor> forward_parts, backward_parts;
            for (int f = 0; f < length; f += short_clip) {
                int begin = f == 0 ? 0 : f - 1;
                int end = std::min(length, f + short_clip);
                auto flows = tuple_tensors(raft_.forward({original.slice(1, begin, end)}));
                forward_parts.push_back(flows.first);
                backward_parts.push_back(flows.second);
            }
            flows_forward = torch::cat(forward_parts, 1);
            flows_backward = torch::cat(backward_parts, 1);
        } else {
            auto flows = tuple_tensors(raft_.forward({original}));
            flows_forward = flows.first;
            flows_backward = flows.second;
        }
        if (use_half_) {
            flow_masks = flow_masks.to(torch::kFloat16);
            flows_forward = flows_forward.to(torch::kFloat16);
            flows_backward = flows_backward.to(torch::kFloat16);
        }
        auto completed = tuple_tensors(flow_.forward({flows_forward, flows_backward, flow_masks}));
        if (use_half_) {
            completed.first = completed.first.to(torch::kFloat32);
            completed.second = completed.second.to(torch::kFloat32);
        }
        torch::Tensor masked_frames = original * (1.0 - masks);
        auto propagated = tuple_tensors(model_.get_method("img_propagation")(
            {masked_frames, completed.first, completed.second, masks}));
        int64_t height = masks.size(3), width = masks.size(4);
        torch::Tensor updated_frames = original * (1.0 - masks) +
            propagated.first.view({1, length, 3, height, width}) * masks;
        torch::Tensor updated_masks = propagated.second;
        std::vector<cv::Mat> output(length);
        std::vector<char> filled(length, 0);
        constexpr int neighbor_stride = kNeighborLength / 2;
        int ref_num = length > 80 ? 8 : -1;
        for (int f = 0; f < length; f += neighbor_stride) {
            std::vector<int64_t> neighbors;
            for (int64_t i = std::max(0, f - neighbor_stride);
                 i < std::min(length, f + neighbor_stride + 1); ++i) {
                neighbors.push_back(i);
            }
            std::vector<int64_t> refs = reference_indices(f, neighbors, length, ref_num);
            std::vector<int64_t> selection = neighbors;
            selection.insert(selection.end(), refs.begin(), refs.end());
            torch::Tensor indices = torch::tensor(selection, torch::TensorOptions().dtype(torch::kLong)).to(device_);
            torch::Tensor selected_frames = updated_frames.index_select(1, indices);
            torch::Tensor selected_masks = masks.index_select(1, indices);
            torch::Tensor selected_updated_masks = updated_masks.index_select(1, indices);
            int64_t local_count = static_cast<int64_t>(neighbors.size());
            torch::Tensor selected_forward = completed.first.slice(1, neighbors.front(), neighbors.front() + local_count - 1);
            torch::Tensor selected_backward = completed.second.slice(1, neighbors.front(), neighbors.front() + local_count - 1);
            torch::Tensor predicted = model_.forward({selected_frames, selected_forward, selected_backward,
                                                      selected_masks, selected_updated_masks, local_count}).toTensor();
            for (int64_t i = 0; i < local_count; ++i) {
                int index = static_cast<int>(neighbors[static_cast<size_t>(i)]);
                torch::Tensor original_unit = original[0][index].to(torch::kFloat32).add(1.0).div(2.0);
                torch::Tensor predicted_unit = predicted[0][i].to(torch::kFloat32).add(1.0).div(2.0);
                torch::Tensor current_mask = masks[0][index].to(torch::kFloat32);
                cv::Mat image = rgb_tensor_to_bgr(predicted_unit * current_mask + original_unit * (1.0 - current_mask));
                if (!filled[index]) {
                    output[index] = image;
                    filled[index] = 1;
                } else {
                    cv::Mat blended = image.clone();
                    for (int row = 0; row < image.rows; ++row) {
                        const uint8_t* a = output[index].ptr<uint8_t>(row);
                        const uint8_t* b = image.ptr<uint8_t>(row);
                        uint8_t* dst = blended.ptr<uint8_t>(row);
                        for (int x = 0; x < image.cols * 3; ++x) dst[x] = static_cast<uint8_t>(0.5f * a[x] + 0.5f * b[x]);
                    }
                    output[index] = blended;
                }
            }
        }
        return output;
    } catch (const c10::Error& error) {
        throw JobError(("propainter_inference_failed " + std::string(error.what())).c_str());
    }
}

std::vector<cv::Mat> ProPainterInpaint::operator()(const std::vector<cv::Mat>& frames, const cv::Mat& mask) {
    if (frames.empty()) return {};
    int height = frames[0].rows, width = frames[0].cols;
    std::vector<InpaintArea> areas = inpaint_areas(width, height, width * 3 / 16, mask, 8);
    std::vector<cv::Mat> result;
    result.reserve(frames.size());
    for (const auto& frame : frames) result.push_back(frame.clone());
    for (const auto& area : areas) {
        cv::Rect roi(area.xmin, area.ymin, area.xmax - area.xmin, area.ymax - area.ymin);
        std::vector<cv::Mat> crops;
        crops.reserve(frames.size());
        for (const auto& frame : frames) crops.push_back(frame(roi).clone());
        std::vector<cv::Mat> completed = inpaint_clip(crops, mask(roi).clone());
        for (size_t i = 0; i < frames.size(); ++i) completed[i].copyTo(result[i](roi));
    }
    return result;
}

} // namespace vsr
