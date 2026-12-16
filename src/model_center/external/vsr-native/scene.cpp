#include "scene.h"

#include <opencv2/imgproc.hpp>

namespace vsr {

std::vector<int> scene_division_points(FrameReader& reader, int width, int height) {
    constexpr double kThreshold = 27.0;
    constexpr int kMinSceneLen = 15;
    std::vector<int> points;
    std::vector<uint8_t> bytes;
    cv::Mat previous_hsv;
    int frame_num = 0;
    int last_cut = 0;
    bool first = true;
    while (reader.read(bytes)) {
        cv::Mat frame(height, width, CV_8UC3, bytes.data());
        cv::Mat hsv;
        cv::cvtColor(frame, hsv, cv::COLOR_BGR2HSV);
        double score = 0.0;
        if (!first) {
            std::vector<cv::Mat> current_channels, previous_channels;
            cv::split(hsv, current_channels);
            cv::split(previous_hsv, previous_channels);
            double total = 0.0;
            for (int c = 0; c < 3; ++c) {
                cv::Mat difference;
                cv::absdiff(current_channels[c], previous_channels[c], difference);
                total += cv::sum(difference)[0] / static_cast<double>(frame.total());
            }
            score = total / 3.0;
        }
        if (!first && score >= kThreshold && frame_num - last_cut >= kMinSceneLen) {
            last_cut = frame_num;
            points.push_back(frame_num + 1);
        }
        previous_hsv = hsv;
        first = false;
        ++frame_num;
    }
    return points;
}

} // namespace vsr
