if(NOT DEFINED EXE OR NOT DEFINED WORK OR NOT DEFINED TEST_MODEL)
  message(FATAL_ERROR "EXE, WORK and TEST_MODEL are required")
endif()
if(NOT IS_ABSOLUTE "${TEST_MODEL}" OR NOT EXISTS "${TEST_MODEL}")
  message(FATAL_ERROR "TEST_MODEL must be an existing absolute PP-OCRv5 mobile model path")
endif()
file(TO_CMAKE_PATH "${TEST_MODEL}" model)
get_filename_component(component_dir "${EXE}" DIRECTORY)
set(ffmpeg "${component_dir}/ffmpeg.exe")
file(REMOVE_RECURSE "${WORK}")
file(MAKE_DIRECTORY "${WORK}")
set(input "${WORK}/input.mp4")
set(output "${WORK}/output.mp4")
execute_process(
  COMMAND "${ffmpeg}" -hide_banner -loglevel error -f lavfi -i color=c=blue:s=320x240:r=30:d=1 -c:v libx264 -pix_fmt yuv420p -y "${input}"
  RESULT_VARIABLE result
  OUTPUT_VARIABLE output_log
  ERROR_VARIABLE error_log
  TIMEOUT 60
)
if(NOT result EQUAL 0)
  message(FATAL_ERROR "Could not generate test input: ${output_log} ${error_log}")
endif()
set(job "${WORK}/job.json")
file(WRITE "${job}" "{\"schema\":1,\"input\":\"${input}\",\"output\":\"${output}\",\"inpaint_mode\":\"opencv\",\"ocr_model\":\"PP_OCRv5_MOBILE\",\"device\":\"cpu\",\"band_start\":0.58,\"models\":{\"pp-ocrv5-mobile\":[\"${model}\"]}}")
execute_process(
  COMMAND "${EXE}" --job "${job}"
  RESULT_VARIABLE result
  OUTPUT_VARIABLE output_log
  ERROR_VARIABLE error_log
  TIMEOUT 120
)
if(NOT result EQUAL 0)
  message(FATAL_ERROR "No-subtitle input must pass through successfully: exit=${result}; stdout=${output_log} stderr=${error_log}")
endif()
if(NOT EXISTS "${output}")
  message(FATAL_ERROR "No-subtitle output missing")
endif()
execute_process(
  COMMAND "${ffmpeg}" -v error -i "${output}" -map 0:v:0 -f null -
  RESULT_VARIABLE result
  OUTPUT_VARIABLE output_log
  ERROR_VARIABLE error_log
  TIMEOUT 60
)
if(NOT result EQUAL 0)
  message(FATAL_ERROR "No-subtitle output decode failed: ${output_log} ${error_log}")
endif()
message(STATUS "PASS vsr-runner no-subtitle passthrough; full output decode passed")
