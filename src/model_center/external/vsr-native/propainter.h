#pragma once

#include <filesystem>
#include <vector>

#include <opencv2/core.hpp>
#include <torch/script.h>

namespace vsr {

class ProPainterInpaint {
public:
    ProPainterInpaint(const std::filesystem::path& model_dir, const torch::Device& device);
    std::vector<cv::Mat> operator()(const std::vector<cv::Mat>& frames, const cv::Mat& mask);
private:
    std::vector<cv::Mat> inpaint_clip(const std::vector<cv::Mat>& frames, const cv::Mat& mask);
    torch::jit::Module raft_;
    torch::jit::Module flow_;
    torch::jit::Module model_;
    torch::Device device_;
    bool use_half_ = false;
};

} // namespace vsr
