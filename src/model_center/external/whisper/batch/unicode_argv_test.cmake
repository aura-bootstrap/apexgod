if(NOT DEFINED EXE OR NOT DEFINED WORK)
  message(FATAL_ERROR "EXE and WORK are required")
endif()
file(REMOVE_RECURSE "${WORK}")
file(MAKE_DIRECTORY "${WORK}")
set(wav_base64 "UklGRmQBAABXQVZFZm10IBAAAAABAAEAgD4AAAB9AAACABAAZGF0YUABAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==")
foreach(directory IN ITEMS ascii chinese non_bmp)
  if(directory STREQUAL "ascii")
    set(path "${WORK}/audio")
  elseif(directory STREQUAL "chinese")
    set(path "${WORK}/音频 目录")
  else()
    set(path "${WORK}/音频 😀")
  endif()
  file(MAKE_DIRECTORY "${path}")
  set(wav_${directory} "${path}/silence.wav")
  execute_process(
    COMMAND powershell -NoProfile -Command "$bytes=[Convert]::FromBase64String('${wav_base64}'); [Array]::Resize([ref]$bytes,364); [IO.File]::WriteAllBytes('${wav_${directory}}',$bytes)"
    RESULT_VARIABLE generated
    OUTPUT_VARIABLE generator_output
    ERROR_VARIABLE generator_error
  )
  if(NOT generated EQUAL 0)
    message(FATAL_ERROR "WAV generation failed: ${generator_output} ${generator_error}")
  endif()
endforeach()
function(assert_batch_failure case model wav expected)
  execute_process(
    COMMAND "${EXE}" -m "${model}" -f "${wav}" -l zh -t 4 -ml 1 -sow -ojf -of "${WORK}/output-${case}" -np -ng
    OUTPUT_VARIABLE output
    ERROR_VARIABLE error
    RESULT_VARIABLE result
    TIMEOUT 30
  )
  if(result EQUAL 0)
    message(FATAL_ERROR "${case}: invalid input unexpectedly succeeded")
  endif()
  string(FIND "${error}" "${expected}" found)
  if(found EQUAL -1)
    message(FATAL_ERROR "${case}: expected ${expected}, got stdout=${output} stderr=${error} result=${result}")
  endif()
  message(STATUS "PASS batch Unicode argv ${case}")
endfunction()
assert_batch_failure(ascii_wav "${WORK}/missing.bin" "${WORK}/missing.wav" "wav_open")
assert_batch_failure(chinese_wav "${WORK}/missing.bin" "${WORK}/音频 目录/missing.wav" "wav_open")
assert_batch_failure(non_bmp_wav "${WORK}/missing.bin" "${WORK}/音频 😀/missing.wav" "wav_open")
assert_batch_failure(ascii_model "${WORK}/missing.bin" "${wav_ascii}" "model_load")
assert_batch_failure(chinese_model "${WORK}/模型 目录/missing.bin" "${wav_ascii}" "model_load")
assert_batch_failure(non_bmp_model "${WORK}/模型 😀/missing.bin" "${wav_ascii}" "model_load")
assert_batch_failure(chinese_valid_wav "${WORK}/missing.bin" "${wav_chinese}" "model_load")
assert_batch_failure(non_bmp_valid_wav "${WORK}/missing.bin" "${wav_non_bmp}" "model_load")
