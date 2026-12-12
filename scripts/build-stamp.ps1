function New-BeijingBuildStamp {
    param([DateTimeOffset] $Now = [DateTimeOffset]::Now)

    $beijingTime = [TimeZoneInfo]::ConvertTimeBySystemTimeZoneId($Now, 'China Standard Time')
    $dateStamp = $beijingTime.ToString('yyyyMMdd', [Globalization.CultureInfo]::InvariantCulture)
    return "$dateStamp-local"
}
