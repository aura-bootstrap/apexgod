#include "ocr.h"

#include <algorithm>
#include <array>
#include <cmath>
#include <numeric>

#include <onnxruntime_cxx_api.h>
#include <opencv2/imgproc.hpp>

#include <clipper2/clipper.h>

#include "job.h"

namespace vsr {
namespace {

constexpr double kDetLimitSide = 960.0;
constexpr float kBoxThresh = 0.6f;
constexpr float kDetThresh = 0.3f;
constexpr double kUnclipRatio = 1.5;
constexpr int kMinSize = 3;
constexpr size_t kMaxCandidates = 1000;

int py_round(double value) {
    return static_cast<int>(std::nearbyint(value));
}

using Quad = std::array<cv::Point2f, 4>;

std::pair<Quad, float> mini_boxes(const std::vector<cv::Point2f>& contour) {
    cv::RotatedRect rect = cv::minAreaRect(contour);
    cv::Point2f corners[4];
    rect.points(corners);
    std::vector<cv::Point2f> points(corners, corners + 4);
    std::sort(points.begin(), points.end(), [](const cv::Point2f& a, const cv::Point2f& b) { return a.x < b.x; });
    int i1 = 0, i2 = 0, i3 = 0, i4 = 0;
    if (points[1].y > points[0].y) { i1 = 0; i4 = 1; } else { i1 = 1; i4 = 0; }
    if (points[3].y > points[2].y) { i2 = 2; i3 = 3; } else { i2 = 3; i3 = 2; }
    Quad box = {points[i1], points[i2], points[i3], points[i4]};
    return {box, std::min(rect.size.width, rect.size.height)};
}

float box_score_fast(const cv::Mat& pred, const Quad& box) {
    int width = pred.cols, height = pred.rows;
    float xmin_f = box[0].x, xmax_f = box[0].x, ymin_f = box[0].y, ymax_f = box[0].y;
    for (const auto& p : box) {
        xmin_f = std::min(xmin_f, p.x); xmax_f = std::max(xmax_f, p.x);
        ymin_f = std::min(ymin_f, p.y); ymax_f = std::max(ymax_f, p.y);
    }
    int xmin = std::clamp(static_cast<int>(std::floor(xmin_f)), 0, width - 1);
    int xmax = std::clamp(static_cast<int>(std::ceil(xmax_f)), 0, width - 1);
    int ymin = std::clamp(static_cast<int>(std::floor(ymin_f)), 0, height - 1);
    int ymax = std::clamp(static_cast<int>(std::ceil(ymax_f)), 0, height - 1);
    cv::Mat mask = cv::Mat::zeros(ymax - ymin + 1, xmax - xmin + 1, CV_8UC1);
    std::vector<cv::Point> shifted;
    shifted.reserve(4);
    for (const auto& p : box) {
        shifted.emplace_back(static_cast<int>(p.x - xmin), static_cast<int>(p.y - ymin));
    }
    std::vector<std::vector<cv::Point>> polygons = {shifted};
    cv::fillPoly(mask, polygons, cv::Scalar(1));
    return static_cast<float>(cv::mean(pred(cv::Rect(xmin, ymin, xmax - xmin + 1, ymax - ymin + 1)), mask)[0]);
}

double polygon_area(const Quad& box) {
    double area = 0.0;
    for (size_t i = 0; i < 4; ++i) {
        const auto& a = box[i];
        const auto& b = box[(i + 1) % 4];
        area += static_cast<double>(a.x) * b.y - static_cast<double>(b.x) * a.y;
    }
    return std::abs(area) * 0.5;
}

double polygon_perimeter(const Quad& box) {
    double perimeter = 0.0;
    for (size_t i = 0; i < 4; ++i) {
        const auto& a = box[i];
        const auto& b = box[(i + 1) % 4];
        perimeter += std::hypot(static_cast<double>(a.x) - b.x, static_cast<double>(a.y) - b.y);
    }
    return perimeter;
}

std::vector<cv::Point2f> unclip(const Quad& box) {
    double area = polygon_area(box);
    double perimeter = polygon_perimeter(box);
    if (perimeter <= 0.0) return {};
    double distance = area * kUnclipRatio / perimeter;
    Clipper2Lib::PathD path;
    path.reserve(4);
    for (const auto& p : box) path.emplace_back(p.x, p.y);
    Clipper2Lib::PathsD expanded = Clipper2Lib::InflatePaths(
        Clipper2Lib::PathsD{path}, distance, Clipper2Lib::JoinType::Round, Clipper2Lib::EndType::Polygon);
    if (expanded.empty()) return {};
    std::vector<cv::Point2f> out;
    out.reserve(expanded[0].size());
    for (const auto& p : expanded[0]) out.emplace_back(static_cast<float>(p.x), static_cast<float>(p.y));
    return out;
}

std::vector<Quad> sorted_boxes(std::vector<Quad> boxes) {
    std::stable_sort(boxes.begin(), boxes.end(), [](const Quad& a, const Quad& b) {
        if (a[0].y != b[0].y) return a[0].y < b[0].y;
        return a[0].x < b[0].x;
    });
    for (size_t i = 0; i + 1 < boxes.size(); ++i) {
        for (size_t j = i + 1; j-- > 0;) {
            if (std::abs(boxes[j + 1][0].y - boxes[j][0].y) < 10 && boxes[j + 1][0].x < boxes[j][0].x) {
                std::swap(boxes[j], boxes[j + 1]);
            } else {
                break;
            }
        }
    }
    return boxes;
}

} // namespace

struct TextDetector::Impl {
    Ort::Env env{ORT_LOGGING_LEVEL_WARNING, "vsr-ocr"};
    Ort::Session session;
    Ort::MemoryInfo memory = Ort::MemoryInfo::CreateCpu(OrtArenaAllocator, OrtMemTypeDefault);
    std::string input_name;
    std::string output_name;
    Impl(const std::filesystem::path& model)
        : session(env, model.native().c_str(), Ort::SessionOptions{}) {
        Ort::AllocatorWithDefaultOptions allocator;
        input_name = session.GetInputNameAllocated(0, allocator).get();
        output_name = session.GetOutputNameAllocated(0, allocator).get();
    }
};

TextDetector::TextDetector(const std::filesystem::path& model) {
    try {
        impl_ = new Impl(model);
    } catch (const Ort::Exception&) {
        throw JobError("ocr_model_load_failed");
    }
}

TextDetector::~TextDetector() {
    delete impl_;
}

std::vector<OcrBox> TextDetector::detect(const cv::Mat& bgr) {
    int height = bgr.rows, width = bgr.cols;
    if (height <= 0 || width <= 0 || bgr.type() != CV_8UC3) throw JobError("ocr_failed");
    double ratio = 1.0;
    if (std::max(height, width) > kDetLimitSide) {
        ratio = height > width ? kDetLimitSide / height : kDetLimitSide / width;
    }
    int resize_h = static_cast<int>(height * ratio);
    int resize_w = static_cast<int>(width * ratio);
    resize_h = std::max(py_round(resize_h / 32.0) * 32, 32);
    resize_w = std::max(py_round(resize_w / 32.0) * 32, 32);
    if (resize_h <= 0 || resize_w <= 0) return {};
    cv::Mat resized;
    cv::resize(bgr, resized, cv::Size(resize_w, resize_h));
    static const float mean[3] = {0.485f, 0.456f, 0.406f};
    static const float stddev[3] = {0.229f, 0.224f, 0.225f};
    std::vector<float> input(static_cast<size_t>(resize_h) * resize_w * 3);
    const size_t plane = static_cast<size_t>(resize_h) * resize_w;
    for (int y = 0; y < resize_h; ++y) {
        const uint8_t* row = resized.ptr<uint8_t>(y);
        for (int x = 0; x < resize_w; ++x) {
            for (int c = 0; c < 3; ++c) {
                input[static_cast<size_t>(c) * plane + static_cast<size_t>(y) * resize_w + x] =
                    (row[x * 3 + c] / 255.0f - mean[c]) / stddev[c];
            }
        }
    }
    std::vector<int64_t> shape = {1, 3, resize_h, resize_w};
    Ort::Value tensor = Ort::Value::CreateTensor(impl_->memory, input.data(), input.size(), shape.data(), shape.size());
    std::vector<Ort::Value> outputs;
    try {
        const char* input_names[] = {impl_->input_name.c_str()};
        const char* output_names[] = {impl_->output_name.c_str()};
        outputs = impl_->session.Run(Ort::RunOptions{nullptr}, input_names, &tensor, 1, output_names, 1);
    } catch (const Ort::Exception&) {
        throw JobError("ocr_failed");
    }
    cv::Mat pred(resize_h, resize_w, CV_32FC1);
    const float* pred_data = outputs[0].GetTensorData<float>();
    std::copy_n(pred_data, plane, pred.ptr<float>());
    cv::Mat bitmap;
    cv::compare(pred, cv::Scalar(kDetThresh), bitmap, cv::CMP_GT);
    std::vector<std::vector<cv::Point>> contours;
    cv::findContours(bitmap, contours, cv::RETR_LIST, cv::CHAIN_APPROX_SIMPLE);
    std::vector<Quad> boxes;
    for (size_t i = 0; i < std::min(contours.size(), kMaxCandidates); ++i) {
        std::vector<cv::Point2f> contour;
        contour.reserve(contours[i].size());
        for (const auto& p : contours[i]) contour.emplace_back(static_cast<float>(p.x), static_cast<float>(p.y));
        auto [points, side] = mini_boxes(contour);
        if (side < kMinSize) continue;
        if (box_score_fast(pred, points) < kBoxThresh) continue;
        std::vector<cv::Point2f> expanded = unclip(points);
        if (expanded.size() < 3) continue;
        auto [box, expanded_side] = mini_boxes(expanded);
        if (expanded_side < kMinSize + 2) continue;
        Quad mapped;
        for (size_t k = 0; k < 4; ++k) {
            float x = std::clamp(static_cast<float>(py_round(box[k].x / resize_w * width)), 0.0f, static_cast<float>(width));
            float y = std::clamp(static_cast<float>(py_round(box[k].y / resize_h * height)), 0.0f, static_cast<float>(height));
            mapped[k] = cv::Point2f(x, y);
        }
        boxes.push_back(mapped);
    }
    boxes = sorted_boxes(std::move(boxes));
    std::vector<OcrBox> result;
    result.reserve(boxes.size());
    for (const auto& box : boxes) {
        OcrBox region;
        region.xmin = std::max(static_cast<int>(box[0].x), static_cast<int>(box[3].x));
        region.xmax = std::min(static_cast<int>(box[1].x), static_cast<int>(box[2].x));
        region.ymin = std::max(static_cast<int>(box[0].y), static_cast<int>(box[1].y));
        region.ymax = std::min(static_cast<int>(box[2].y), static_cast<int>(box[3].y));
        result.push_back(region);
    }
    return result;
}

} // namespace vsr
